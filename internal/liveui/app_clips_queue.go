package liveui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/preview"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/queue"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (a *App) addCurrentClipLocked() {
	s := &a.state
	if s.EndSec <= s.StartSec {
		return
	}
	s.NextClipID++
	s.Clips = append(s.Clips, ClipSegment{
		ID:    fmt.Sprintf("c%d", s.NextClipID),
		Label: fmt.Sprintf("Clip %d", s.NextClipID),
		Start: s.StartSec,
		End:   s.EndSec,
	})
	s.StatusMsg = fmt.Sprintf("Added %s (%s → %s) to Cut List", fmt.Sprintf("Clip %d", s.NextClipID), FormatTimestamp(s.StartSec), FormatTimestamp(s.EndSec))
}

func (a *App) splitChaptersLocked() {
	s := &a.state
	if s.Meta == nil || len(s.Meta.Chapters) == 0 {
		return
	}
	s.Clips = nil
	for _, ch := range s.Meta.Chapters {
		end := ch.EndTime
		if end <= ch.StartTime {
			end = s.Meta.Duration
		}
		if end <= ch.StartTime {
			continue
		}
		s.NextClipID++
		label := strings.TrimSpace(ch.Title)
		if label == "" {
			label = fmt.Sprintf("Chapter %d", len(s.Clips)+1)
		}
		s.Clips = append(s.Clips, ClipSegment{
			ID:    fmt.Sprintf("c%d", s.NextClipID),
			Label: label,
			Start: ch.StartTime,
			End:   end,
		})
	}
	s.StatusMsg = fmt.Sprintf("Populated %d chapter clips in Cut List", len(s.Clips))
}

func (a *App) saveHDFrameAsync(sec float64, side string) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	s := &a.state
	if !s.HasFFmpeg {
		s.ErrorMsg = "FFmpeg is required to save HD frame snapshots. Click Download FFmpeg above."
		t := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(t, true)
		return
	}
	if s.Meta == nil || s.Meta.StreamURL == "" {
		s.ErrorMsg = "Preview a video with a playable stream first before saving an HD frame snapshot."
		t := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(t, true)
		return
	}
	ffBin := s.FFmpegPath
	streamURL := s.Meta.StreamURL
	outDir := s.OutputDir
	baseName := sanitizeFilename(s.Meta.Title)
	if baseName == "" {
		baseName = "frame"
	}
	rawPath := filepath.Join(outDir, fmt.Sprintf("%s_%s_%s.png", baseName, side, strings.ReplaceAll(FormatTimestamp(sec), ":", "-")))
	outPath := engine.UniqueOutputPath(rawPath)
	s.StatusMsg = fmt.Sprintf("Saving HD %s frame…", side)
	baseCtx, _ := a.workerCtxLocked()
	t := RenderTree(a.state)
	a.mu.Unlock()
	a.renderTree(t, true)

	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		err := preview.SaveHDFrame(baseCtx, ffBin, streamURL, sec, outPath)
		a.mu.Lock()
		if err != nil {
			a.state.ErrorMsg = "HD Snapshot failed: " + pluginapi.RedactString(err.Error())
			a.state.StatusMsg = ""
		} else {
			a.state.ErrorMsg = ""
			a.state.LastSnapshotPath = outPath
			a.state.StatusMsg = "Saved HD snapshot: " + filepath.Base(outPath)
			a.recordHistoryEntryLocked(job.HistoryEntry{
				ID:          a.nextHistoryIDLocked(),
				Operation:   "snapshot",
				Title:       filepath.Base(outPath),
				Summary:     fmt.Sprintf("HD snapshot (%s)", side),
				OutputFile:  outPath,
				OutputDir:   filepath.Dir(outPath),
				Outputs:     []string{outPath},
				FileCount:   1,
				Status:      "done",
				CompletedAt: time.Now().UTC(),
			})
		}
		t := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(t, true)
	}()
}

func (a *App) triggerSponsorBlockFetchLocked() {
	s := &a.state
	if s.Meta == nil || a.closed {
		return
	}
	vid := engine.ExtractYouTubeVideoID(s.URL)
	if vid == "" {
		return
	}
	if a.sbCancel != nil {
		a.sbCancel()
	}
	baseCtx, _ := a.workerCtxLocked()
	sbCtx, cancel := context.WithCancel(baseCtx)
	a.sbCancel = cancel
	seq := a.previewSeq
	dur := s.Meta.Duration
	cats := selectedKeys(s.SponsorBlockCats)

	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer cancel()
		segs, err := preview.FetchSponsorBlockSegments(sbCtx, nil, "", vid, cats, dur)
		if sbCtx.Err() != nil {
			return
		}
		a.mu.Lock()
		if seq != a.previewSeq || a.closed {
			a.mu.Unlock()
			return
		}
		if err == nil {
			a.state.SponsorSegs = segs
		} else {
			a.state.PreviewNote = "SponsorBlock overlay unavailable right now."
		}
		t := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(t, true)
	}()
}

func (a *App) startUpdateYTDLPLocked() {
	if a.state.UpdatingYTDLP || !a.state.HasYTDLP || a.closed {
		return
	}
	if a.updateCancel != nil {
		a.updateCancel()
	}
	baseCtx, _ := a.workerCtxLocked()
	uctx, cancel := context.WithCancel(baseCtx)
	a.updateCancel = cancel
	ytBin := a.state.YTDLPPath
	a.state.UpdatingYTDLP = true
	a.state.StatusMsg = "Updating yt-dlp…"

	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer cancel()
		msg, err := engine.UpdateYTDLP(uctx, ytBin)
		a.mu.Lock()
		a.state.UpdatingYTDLP = false
		if err != nil && uctx.Err() == nil {
			a.state.ErrorMsg = err.Error()
			a.state.StatusMsg = ""
		} else if uctx.Err() == nil {
			a.state.ErrorMsg = ""
			a.state.StatusMsg = msg
		}
		t := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(t, true)
	}()
}

func (a *App) enqueueCurrent(startImmediately bool) {
	a.mu.Lock()
	cleanURL, err := engine.ParseURL(a.state.URL)
	if err != nil {
		a.state.ErrorMsg = err.Error()
		t := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(t, true)
		return
	}
	s := &a.state
	title := cleanURL
	if s.Meta != nil && s.Meta.Title != "" {
		title = s.Meta.Title
	}
	baseOpts := s.buildCurrentCommandOptions()
	baseOpts.URL = cleanURL

	clips := append([]ClipSegment(nil), s.Clips...)
	preset := s.ActivePreset
	if len(clips) > 0 {
		for idx, cl := range clips {
			co := baseOpts
			co.TimeStart = FormatTimestamp(cl.Start)
			co.TimeEnd = FormatTimestamp(cl.End)
			if co.FilenameTemplate == "" {
				co.FilenameTemplate = fmt.Sprintf("%%(title)s_clip%02d", idx+1)
			} else {
				co.FilenameTemplate = fmt.Sprintf("%s_clip%02d", co.FilenameTemplate, idx+1)
			}
			a.mu.Unlock()
			a.queueMgr.Add(title, cleanURL, preset, fmt.Sprintf("%s (%s→%s)", cl.Label, co.TimeStart, co.TimeEnd), co)
			a.mu.Lock()
		}
	} else {
		label := ""
		if baseOpts.TimeStart != "" || baseOpts.TimeEnd != "" {
			label = fmt.Sprintf("%s → %s", baseOpts.TimeStart, baseOpts.TimeEnd)
		}
		a.mu.Unlock()
		a.queueMgr.Add(title, cleanURL, preset, label, baseOpts)
		a.mu.Lock()
	}

	a.state.ErrorMsg = ""
	a.state.ActiveTab = "queue"
	a.mu.Unlock()

	if startImmediately {
		a.startQueue()
	} else {
		a.syncQueueAndRender(true)
	}
}

func (a *App) startQueue() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.refreshHelpersLocked()
	if !a.state.HasYTDLP {
		a.state.ErrorMsg = "yt-dlp is required before starting downloads. Click Download yt-dlp above."
		t := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(t, true)
		return
	}
	ytBin := a.state.YTDLPPath
	ffBin := a.state.FFmpegPath
	workers := a.state.ParallelDownloads
	autoRetry := a.state.AutoRetry
	baseCtx, _ := a.workerCtxLocked()
	a.mu.Unlock()

	policy := engine.RetryPolicy{MaxAttempts: 1}
	if autoRetry {
		policy = engine.DefaultRetryPolicy()
	}

	a.queueMgr.Start(baseCtx, workers, func(jctx context.Context, item queue.Item, onProg func(pluginapi.Progress)) (pluginapi.RunResult, error) {
		var beforeSubs map[string]time.Time
		if item.Options.TranscriptOnly && item.Options.SubFormat == "txt" {
			beforeSubs = snapshotSubtitleMtimes(item.Options.OutputDir)
		}

		job := engine.DownloadJob{
			BinaryPath:     ytBin,
			FFmpegPath:     ffBin,
			CommandOptions: item.Options,
		}
		res, err := job.RunWithRetry(jctx, policy, onProg)
		if err != nil {
			return res, err
		}
		if item.Options.OutputFormat == "gif" && len(res.Outputs) > 0 {
			if ffBin == "" {
				return res, engine.ErrMissingFFmpeg
			}
			inVid := res.Outputs[0]
			outGIF := engine.UniqueOutputPath(strings.TrimSuffix(inVid, filepath.Ext(inVid)) + ".gif")
			if gerr := engine.ExportGIF(jctx, ffBin, inVid, outGIF); gerr != nil {
				return res, gerr
			}
			_ = os.Remove(inVid)
			res.Outputs = []string{outGIF}
			res.Summary = "Saved " + filepath.Base(outGIF)
		} else if item.Options.TranscriptOnly && item.Options.SubFormat == "txt" {
			subFiles := collectJobSubtitleOutputs(res.Outputs, item.Options.OutputDir, beforeSubs)
			var txtOuts []string
			for _, src := range subFiles {
				dst := strings.TrimSuffix(src, filepath.Ext(src)) + ".txt"
				if cerr := engine.CleanTranscript(src, dst); cerr != nil {
					a.loggerLocked().Warn("clean transcript failed", "file", filepath.Base(src), "err", pluginapi.RedactString(cerr.Error()))
				} else {
					txtOuts = append(txtOuts, dst)
				}
			}
			if len(txtOuts) > 0 {
				res.Outputs = txtOuts
				res.Summary = fmt.Sprintf("Saved %d transcript(s)", len(txtOuts))
			}
		}
		a.recordQueueSuccess(item, res)
		return res, nil
	})
}

func (a *App) initHistoryForDirLocked(dataDir string) {
	if a.history != nil && a.historyPath == "" {
		return
	}
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return
	}
	hp := filepath.Join(filepath.Clean(dir), "history.json")
	if a.history == nil || a.historyPath != hp {
		a.historyPath = hp
		a.history = job.NewHistoryStore[job.HistoryEntry](hp)
	}
}

func (a *App) loadHistoryLocked() []job.HistoryEntry {
	if a.history == nil {
		return nil
	}
	return a.history.All()
}

func (a *App) nextHistoryIDLocked() string {
	a.historySeq++
	return fmt.Sprintf("ytadv-%d-%d", time.Now().UnixNano(), a.historySeq)
}

func (a *App) recordHistoryEntryLocked(entry job.HistoryEntry) {
	if a.history == nil {
		return
	}
	if err := a.history.Add(entry); err != nil {
		a.loggerLocked().Warn("failed to record history", "err", pluginapi.RedactString(err.Error()))
	}
	a.state.History = a.history.All()
}

func (a *App) recordQueueSuccess(item queue.Item, res pluginapi.RunResult) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.history == nil {
		return
	}
	outputs := append([]string(nil), res.Outputs...)
	outFile := ""
	if len(outputs) > 0 {
		outFile = outputs[0]
	}
	outDir := item.Options.OutputDir
	if outFile != "" {
		outDir = filepath.Dir(outFile)
	}
	title := strings.TrimSpace(item.Title)
	if title == "" && outFile != "" {
		title = filepath.Base(outFile)
	}
	if strings.Contains(title, "://") {
		title = pluginapi.RedactURL(title)
	} else {
		title = pluginapi.RedactString(title)
	}
	if title == "" {
		title = "Download"
	}
	summary := pluginapi.RedactString(strings.TrimSpace(res.Summary))
	if summary == "" {
		summary = pluginapi.RedactString(strings.TrimSpace(item.PresetName))
	}
	op := "download"
	if item.Options.OutputFormat == "gif" {
		op = "gif"
	} else if item.Options.TranscriptOnly {
		op = "transcript"
	}
	a.recordHistoryEntryLocked(job.HistoryEntry{
		ID:          a.nextHistoryIDLocked(),
		Operation:   op,
		Title:       title,
		Summary:     summary,
		OutputFile:  outFile,
		OutputDir:   outDir,
		Outputs:     outputs,
		FileCount:   len(outputs),
		Status:      "done",
		CompletedAt: time.Now().UTC(),
	})
}

func resolveHistoryEntryID(entries []job.HistoryEntry, targetSafeID string) string {
	used := make(map[string]int, len(entries))
	for i, e := range entries {
		if i >= 50 {
			break
		}
		base := sanitizeHistorySeg(e.ID, fmt.Sprintf("item_%d", i+1))
		used[base]++
		safeID := base
		if used[base] > 1 {
			safeID = fmt.Sprintf("%s_%d", base, used[base])
			if len(safeID) > 32 {
				safeID = safeID[:32]
			}
		}
		if safeID == targetSafeID {
			return e.ID
		}
	}
	return ""
}

func sanitizeHistorySeg(raw, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			b.WriteRune(r)
			if b.Len() >= 32 {
				break
			}
		} else {
			b.WriteByte('_')
			if b.Len() >= 32 {
				break
			}
		}
	}
	if b.Len() == 0 {
		return fallback
	}
	return b.String()
}

func snapshotSubtitleMtimes(dir string) map[string]time.Time {
	m := make(map[string]time.Time)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return m
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".vtt") || strings.HasSuffix(name, ".srt") {
			if info, ierr := e.Info(); ierr == nil {
				m[filepath.Join(dir, name)] = info.ModTime()
			}
		}
	}
	return m
}

func collectJobSubtitleOutputs(outputs []string, outDir string, before map[string]time.Time) []string {
	var subs []string
	seen := make(map[string]struct{})
	for _, p := range outputs {
		if strings.HasSuffix(p, ".vtt") || strings.HasSuffix(p, ".srt") {
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				subs = append(subs, p)
			}
		}
	}
	if len(subs) > 0 {
		return subs
	}
	// Fallback: only newly created/modified .vtt/.srt files since this job started.
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".vtt") && !strings.HasSuffix(name, ".srt") {
			continue
		}
		full := filepath.Join(outDir, name)
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		prev, existed := before[full]
		if !existed || info.ModTime().After(prev) {
			subs = append(subs, full)
		}
	}
	return subs
}

func (a *App) syncQueueAndRender(force bool) {
	items, running := a.queueMgr.Snapshot()
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.state.QueueItems = items
	a.state.QueueRunning = running
	t := RenderTree(a.state)
	a.mu.Unlock()
	a.renderTree(t, force)
}

func (a *App) renderTree(tree pluginapi.UITree, force bool) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	sess := a.session
	if sess == nil {
		a.mu.Unlock()
		return
	}
	now := time.Now()
	if !force && now.Sub(a.lastRender) < renderMinGap {
		a.mu.Unlock()
		return
	}
	a.lastRender = now
	log := a.loggerLocked()
	a.mu.Unlock()

	a.renderMu.Lock()
	err := sess.Render(tree)
	a.renderMu.Unlock()
	if err != nil {
		log.Error("Live UI render failed", "err", pluginapi.RedactString(err.Error()))
	}
}

func selectedKeys(m map[string]bool) []string {
	var out []string
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func isTildePath(p string) bool {
	p = strings.TrimSpace(p)
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

// shouldKeepExpandedDir prevents a sidecar reload from overwriting a host-expanded
// absolute directory setting with an empty value or an unexpanded tilde path
// (since sidecar HOME/USERPROFILE points to a private work directory).
func shouldKeepExpandedDir(existing, incoming string, isOpen bool) bool {
	existing = strings.TrimSpace(existing)
	if existing == "" || !filepath.IsAbs(existing) {
		return false
	}
	incoming = strings.TrimSpace(incoming)
	if incoming == "" {
		return true
	}
	if !isTildePath(incoming) {
		return false
	}
	if isOpen {
		return true
	}
	suffix := strings.TrimPrefix(filepath.ToSlash(incoming), "~")
	if suffix == "" || suffix == "/" {
		return true
	}
	return strings.HasSuffix(strings.ToLower(filepath.ToSlash(filepath.Clean(existing))), strings.ToLower(suffix))
}

// ExpandHome expands a leading ~ or ~/ or ~\ to the user's home directory and cleans the path.
func ExpandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Clean(home)
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return filepath.Clean(p)
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteRune('_')
		}
		if b.Len() >= 48 {
			break
		}
	}
	return b.String()
}
