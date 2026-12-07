package queue

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestQueueParallelContinueAndRetry(t *testing.T) {
	var changes atomic.Int32
	var forced atomic.Int32
	mgr := NewManager(func(force bool) {
		changes.Add(1)
		if force {
			forced.Add(1)
		}
	})

	id1 := mgr.Add("Item 1", "https://example.com/1", "Best MP4", "", engine.CommandOptions{URL: "https://example.com/1"})
	id2 := mgr.Add("Item 2", "https://example.com/2", "Best MP4", "", engine.CommandOptions{URL: "https://example.com/2"})
	id3 := mgr.Add("Item 3", "https://example.com/3", "Best MP4", "", engine.CommandOptions{URL: "https://example.com/3"})

	var failOnce atomic.Bool
	failOnce.Store(true)

	execFn := func(ctx context.Context, item Item, onProgress func(pluginapi.Progress)) (pluginapi.RunResult, error) {
		onProgress(pluginapi.Progress{Done: 50, Total: 100, Unit: "%", Message: "50%"})
		if item.ID == id2 && failOnce.Swap(false) {
			return pluginapi.RunResult{}, errors.New("transient error")
		}
		return pluginapi.RunResult{Outputs: []string{"/tmp/" + item.ID + ".mp4"}, Summary: "Saved " + item.ID}, nil
	}

	mgr.Start(t.Context(), 2, execFn)
	if err := mgr.Wait(t.Context()); err != nil {
		t.Fatalf("Wait failed: %v", err)
	}

	items, running := mgr.Snapshot()
	if running {
		t.Fatal("expected queue to finish")
	}
	if items[0].Status != StatusDone || items[1].Status != StatusFailed || items[2].Status != StatusDone {
		t.Fatalf("unexpected statuses after first run: %+v", items)
	}
	if forced.Load() == 0 {
		t.Fatal("expected forced terminal updates")
	}

	if n := mgr.RetryFailed(); n != 1 {
		t.Fatalf("expected 1 failed item requeued, got %d", n)
	}
	mgr.Start(t.Context(), 1, execFn)
	if err := mgr.Wait(t.Context()); err != nil {
		t.Fatalf("Wait after retry failed: %v", err)
	}
	items, _ = mgr.Snapshot()
	if items[1].Status != StatusDone {
		t.Fatalf("expected item %s to succeed on retry, got %+v", id2, items[1])
	}

	mgr.ClearCompleted()
	items, _ = mgr.Snapshot()
	if len(items) != 0 {
		t.Fatalf("expected 0 items after ClearCompleted, got %d (id1=%s id3=%s)", len(items), id1, id3)
	}
}

func TestQueueConcurrentRemoveAndPanicRecovery(t *testing.T) {
	mgr := NewManager(nil)
	id1 := mgr.Add("First", "https://example.com/1", "Best MP4", "", engine.CommandOptions{URL: "https://example.com/1"})
	id2 := mgr.Add("Second", "https://example.com/2", "Best MP4", "", engine.CommandOptions{URL: "https://example.com/2"})
	id3 := mgr.Add("Third", "https://example.com/3", "Best MP4", "", engine.CommandOptions{URL: "https://example.com/3"})

	started := make(chan struct{})
	release := make(chan struct{})

	execFn := func(ctx context.Context, item Item, onProgress func(pluginapi.Progress)) (pluginapi.RunResult, error) {
		if item.ID == id2 {
			close(started)
			<-release
			panic("boom in worker")
		}
		return pluginapi.RunResult{Outputs: []string{"/tmp/" + item.ID + ".mp4"}}, nil
	}

	mgr.Remove(id1) // Remove before start shifts indices.
	mgr.Start(t.Context(), 1, execFn)
	<-started
	mgr.Remove(id3) // Remove queued item while id2 is running.
	close(release)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := mgr.Wait(ctx); err != nil {
		t.Fatalf("Wait failed: %v", err)
	}

	items, running := mgr.Snapshot()
	if running {
		t.Fatal("expected queue stopped")
	}
	if len(items) != 1 || items[0].ID != id2 || items[0].Status != StatusFailed {
		t.Fatalf("expected only %s failed after panic recovery, got %+v", id2, items)
	}
}
