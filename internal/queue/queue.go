package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

type Status string

const (
	StatusQueued   Status = "queued"
	StatusRunning  Status = "running"
	StatusDone     Status = "done"
	StatusFailed   Status = "failed"
	StatusCanceled Status = "canceled"
)

type Item struct {
	ID         string
	Title      string
	URL        string
	Label      string
	Options    engine.CommandOptions
	Status     Status
	Progress   float64
	Message    string
	Outputs    []string
	Error      string
	PresetName string
}

// Executor runs a single queue item's download + optional post-processing.
type Executor func(ctx context.Context, item Item, onProgress func(pluginapi.Progress)) (pluginapi.RunResult, error)

// Manager coordinates a bounded parallel download queue (1..3 workers) with retry,
// cancel, panic recovery, and ID-keyed updates.
type Manager struct {
	mu       sync.Mutex
	items    []Item
	nextID   int
	running  bool
	cancelFn context.CancelFunc
	onChange func(force bool)
	logger   *slog.Logger
	wg       sync.WaitGroup
}

func NewManager(onChange func(force bool)) *Manager {
	return &Manager{onChange: onChange}
}

func (m *Manager) SetLogger(l *slog.Logger) {
	m.mu.Lock()
	m.logger = l
	m.mu.Unlock()
}

func (m *Manager) log() *slog.Logger {
	m.mu.Lock()
	l := m.logger
	m.mu.Unlock()
	if l == nil {
		return pluginapi.DefaultLogger().With("component", "queue")
	}
	return l.With("component", "queue")
}

func (m *Manager) Add(title, urlStr, presetName, label string, opts engine.CommandOptions) string {
	m.mu.Lock()
	m.nextID++
	id := fmt.Sprintf("q%d", m.nextID)
	if strings.TrimSpace(title) == "" {
		title = urlStr
	}
	m.items = append(m.items, Item{
		ID:         id,
		Title:      title,
		URL:        urlStr,
		Label:      label,
		PresetName: presetName,
		Options:    opts,
		Status:     StatusQueued,
		Message:    "Queued",
	})
	cb := m.onChange
	m.mu.Unlock()
	m.log().Info("queue item added", "job_id", id, "title", redactTitleForLog(title), "preset", presetName)
	if cb != nil {
		cb(true)
	}
	return id
}

func (m *Manager) Remove(id string) {
	m.mu.Lock()
	removed := false
	filtered := m.items[:0]
	for _, it := range m.items {
		if it.ID == id && it.Status != StatusRunning {
			removed = true
			continue
		}
		filtered = append(filtered, it)
	}
	clear(m.items[len(filtered):])
	m.items = filtered
	cb := m.onChange
	m.mu.Unlock()
	if removed {
		m.log().Debug("queue item removed", "job_id", id)
		if cb != nil {
			cb(true)
		}
	}
}

func (m *Manager) ClearCompleted() {
	m.mu.Lock()
	cleared := 0
	filtered := m.items[:0]
	for _, it := range m.items {
		if it.Status == StatusDone || it.Status == StatusCanceled {
			cleared++
			continue
		}
		filtered = append(filtered, it)
	}
	clear(m.items[len(filtered):])
	m.items = filtered
	cb := m.onChange
	m.mu.Unlock()
	if cleared > 0 {
		m.log().Debug("cleared completed queue items", "count", cleared)
		if cb != nil {
			cb(true)
		}
	}
}

func (m *Manager) RetryFailed() int {
	m.mu.Lock()
	count := 0
	for i := range m.items {
		if m.items[i].Status == StatusFailed || m.items[i].Status == StatusCanceled {
			m.items[i].Status = StatusQueued
			m.items[i].Progress = 0
			m.items[i].Error = ""
			m.items[i].Message = "Queued for retry"
			count++
		}
	}
	cb := m.onChange
	m.mu.Unlock()
	if count > 0 {
		m.log().Info("re-queued failed/canceled items", "count", count)
		if cb != nil {
			cb(true)
		}
	}
	return count
}

func (m *Manager) CancelActive() {
	m.mu.Lock()
	cancel := m.cancelFn
	running := m.running
	m.mu.Unlock()
	if running {
		m.log().Info("canceling active queue")
	}
	if cancel != nil {
		cancel()
	}
}

// Wait blocks until any active queue run finishes or ctx is canceled.
func (m *Manager) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) Snapshot() ([]Item, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Item, len(m.items))
	for i, it := range m.items {
		it.Outputs = slices.Clone(it.Outputs)
		out[i] = it
	}
	return out, m.running
}

// Start processes all queued items using a bounded worker pool (1..3).
func (m *Manager) Start(parentCtx context.Context, workers int, execFn Executor) {
	if workers < 1 {
		workers = 1
	}
	if workers > 3 {
		workers = 3
	}

	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parentCtx)
	m.running = true
	m.cancelFn = cancel
	cbStart := m.onChange
	m.mu.Unlock()

	m.log().Info("queue started", "workers", workers)
	if cbStart != nil {
		cbStart(true)
	}

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			cancel()
			m.mu.Lock()
			m.running = false
			m.cancelFn = nil
			cb := m.onChange
			m.mu.Unlock()
			m.log().Info("queue stopped")
			if cb != nil {
				cb(true)
			}
		}()

		var workerWG sync.WaitGroup
		for w := 0; w < workers; w++ {
			workerWG.Add(1)
			go func() {
				defer workerWG.Done()
				for {
					item, ok := m.claimNext()
					if !ok {
						return
					}
					if ctx.Err() != nil {
						m.finishItem(item.ID, StatusCanceled, 0, "Canceled", nil, "")
						return
					}

					res, err := m.runSafe(ctx, item, execFn)
					if err != nil {
						if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
							m.log().Info("queue item canceled", "job_id", item.ID)
							m.finishItem(item.ID, StatusCanceled, 0, "Canceled", nil, "")
						} else {
							m.log().Error("queue item failed", "job_id", item.ID, "err", pluginapi.RedactString(err.Error()))
							m.finishItem(item.ID, StatusFailed, 0, "Failed", nil, err.Error())
						}
						continue
					}
					msg := res.Summary
					if msg == "" && len(res.Outputs) > 0 {
						msg = "Saved " + filepath.Base(res.Outputs[0])
					}
					m.log().Info("queue item completed", "job_id", item.ID, "outputs", len(res.Outputs))
					m.finishItem(item.ID, StatusDone, 100, msg, res.Outputs, "")
				}
			}()
		}
		workerWG.Wait()
	}()
}

func (m *Manager) runSafe(ctx context.Context, item Item, execFn Executor) (res pluginapi.RunResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			m.log().Error("queue worker panicked", "job_id", item.ID, "panic", pluginapi.RedactString(fmt.Sprint(r)))
			err = fmt.Errorf("internal worker panic: %v", r)
		}
	}()
	return execFn(ctx, item, func(p pluginapi.Progress) {
		m.updateProgress(item.ID, p.Done, p.Message)
	})
}

func (m *Manager) findIndexByIDLocked(id string) int {
	for i := range m.items {
		if m.items[i].ID == id {
			return i
		}
	}
	return -1
}

func (m *Manager) claimNext() (Item, bool) {
	m.mu.Lock()
	var claimed Item
	var ok bool
	for i := range m.items {
		if m.items[i].Status == StatusQueued {
			m.items[i].Status = StatusRunning
			m.items[i].Progress = 0
			m.items[i].Error = ""
			m.items[i].Message = "Starting..."
			claimed = m.items[i]
			ok = true
			break
		}
	}
	cb := m.onChange
	m.mu.Unlock()
	if ok {
		m.log().Info("queue item claimed", "job_id", claimed.ID, "title", redactTitleForLog(claimed.Title))
		if cb != nil {
			cb(true)
		}
	}
	return claimed, ok
}

func redactTitleForLog(title string) string {
	if strings.Contains(title, "://") {
		return pluginapi.RedactURL(title)
	}
	return pluginapi.RedactString(title)
}

func (m *Manager) updateProgress(id string, pct float64, msg string) {
	m.mu.Lock()
	updated := false
	if idx := m.findIndexByIDLocked(id); idx >= 0 && m.items[idx].Status == StatusRunning {
		m.items[idx].Progress = pct
		if msg != "" {
			m.items[idx].Message = msg
		}
		updated = true
	}
	cb := m.onChange
	m.mu.Unlock()
	if updated && cb != nil {
		cb(false)
	}
}

func (m *Manager) finishItem(id string, st Status, pct float64, msg string, outputs []string, errMsg string) {
	m.mu.Lock()
	updated := false
	if idx := m.findIndexByIDLocked(id); idx >= 0 {
		m.items[idx].Status = st
		m.items[idx].Progress = pct
		m.items[idx].Message = msg
		m.items[idx].Outputs = slices.Clone(outputs)
		m.items[idx].Error = errMsg
		updated = true
	}
	cb := m.onChange
	m.mu.Unlock()
	if updated && cb != nil {
		cb(true)
	}
}
