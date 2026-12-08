package liveui

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/queue"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestHistoryUsesSettingPluginDataDirNotTempDir(t *testing.T) {
	tempFallback := t.TempDir()
	realDataDir := t.TempDir()
	outDir := t.TempDir()
	outFile := filepath.Join(outDir, "clip.mp4")

	app := NewApp(tempFallback)
	defer func() { _ = app.Close(context.Background()) }()

	_, err := app.Open(context.Background(), pluginapi.UIOpenParams{
		Settings: map[string]string{
			pluginapi.SettingPluginDataDir: realDataDir,
		},
	}, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	app.recordQueueSuccess(queue.Item{
		ID:         "q1",
		Title:      "https://example.com/watch?v=abc&token=secret123",
		PresetName: "Universal MP4",
		Options:    engine.CommandOptions{OutputDir: outDir},
	}, pluginapi.RunResult{
		Outputs: []string{outFile},
		Summary: "Saved clip.mp4",
	})

	if _, err := os.Stat(filepath.Join(tempFallback, "history.json")); !os.IsNotExist(err) {
		t.Fatalf("expected tempFallback/history.json NOT to be written, err=%v", err)
	}

	realHistPath := filepath.Join(realDataDir, "history.json")
	raw, err := os.ReadFile(realHistPath)
	if err != nil {
		t.Fatalf("read real history.json: %v", err)
	}
	if strings.Contains(string(raw), "secret123") {
		t.Fatalf("expected token redacted from history.json, got %s", string(raw))
	}

	var entries []job.HistoryEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("unmarshal history.json: %v", err)
	}
	if len(entries) != 1 || entries[0].OutputFile != outFile {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}

func TestHistoryTabRenderEmptyPopulatedAndSafeReveal(t *testing.T) {
	s := State{
		ViewportW: 1200,
		ViewportH: 800,
		ActiveTab: "history",
	}
	tree := RenderTree(s)
	tree.Rev = 1
	if err := tree.Validate(); err != nil {
		t.Fatalf("empty history tree invalid: %v", err)
	}
	if findNodeByID(tree.Root, "hist_empty") == nil {
		t.Fatalf("expected hist_empty node")
	}
	if findNodeByID(tree.Root, "hist_clear") != nil {
		t.Fatalf("did not expect hist_clear when empty")
	}

	absFile := filepath.Join(t.TempDir(), "done.mp4")
	s.History = []job.HistoryEntry{
		{
			ID:          "ytadv-1",
			Operation:   "download",
			Title:       "Demo Video",
			Summary:     "1080p MP4",
			OutputFile:  absFile,
			Outputs:     []string{absFile},
			CompletedAt: time.Now().UTC(),
		},
		{
			ID:          "ytadv-rel",
			Operation:   "download",
			Title:       "Relative Path",
			OutputFile:  "relative/path.mp4",
			CompletedAt: time.Now().UTC(),
		},
	}
	tree = RenderTree(s)
	tree.Rev = 1
	if err := tree.Validate(); err != nil {
		t.Fatalf("populated history tree invalid: %v", err)
	}
	if findNodeByID(tree.Root, "hist_clear") == nil {
		t.Fatalf("expected hist_clear button")
	}
	rev := findNodeByID(tree.Root, "hist_reveal_ytadv-1")
	if rev == nil {
		t.Fatalf("expected hist_reveal_ytadv-1 button")
	}
	bp, err := pluginapi.DecodeProps[pluginapi.UIButtonProps](*rev)
	if err != nil || bp.ShellAction != pluginapi.ShellActionReveal || bp.ShellPath != absFile {
		t.Fatalf("unexpected reveal props: %+v err=%v", bp, err)
	}
	if findNodeByID(tree.Root, "hist_reveal_ytadv-rel") != nil {
		t.Fatalf("expected relative path reveal button omitted")
	}
}

func TestHistoryDeleteClearAndCrossProcessSync(t *testing.T) {
	dataDir := t.TempDir()
	app := NewApp(dataDir)
	defer func() { _ = app.Close(context.Background()) }()

	if _, err := app.Open(context.Background(), pluginapi.UIOpenParams{
		Settings: map[string]string{pluginapi.SettingPluginDataDir: dataDir},
	}, nil); err != nil {
		t.Fatalf("Open: %v", err)
	}

	out1 := filepath.Join(t.TempDir(), "one.mp4")
	out2 := filepath.Join(t.TempDir(), "two.mp4")
	app.mu.Lock()
	app.recordHistoryEntryLocked(job.HistoryEntry{ID: "legacy:id/1", Title: "One", OutputFile: out1, CompletedAt: time.Now().UTC()})
	app.recordHistoryEntryLocked(job.HistoryEntry{ID: "ytadv-2", Title: "Two", OutputFile: out2, CompletedAt: time.Now().UTC()})
	app.mu.Unlock()

	// Delete sanitized ID via UI event.
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "hist_del_legacy_id_1", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("delete event: %v", err)
	}
	app.mu.Lock()
	if len(app.state.History) != 1 || app.state.History[0].ID != "ytadv-2" {
		app.mu.Unlock()
		t.Fatalf("expected ytadv-2 remaining, got %+v", app.state.History)
	}
	app.mu.Unlock()

	// Simulate host Global History clearing history.json externally.
	hp := filepath.Join(dataDir, "history.json")
	if err := os.WriteFile(hp, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(hp, future, future)

	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "main_tabs", Kind: pluginapi.UIEventSelect, Value: "history"}, nil); err != nil {
		t.Fatalf("switch to history tab: %v", err)
	}
	app.mu.Lock()
	count := len(app.state.History)
	app.mu.Unlock()
	if count != 0 {
		t.Fatalf("expected 0 items after external clear + tab switch, got %d", count)
	}
}

func TestOpenFolderAndSnapshotRevealSafeShellPath(t *testing.T) {
	dir := t.TempDir()
	snap := filepath.Join(dir, "frame.png")
	s := State{
		ViewportW:        1200,
		ViewportH:        800,
		OutputDir:        dir,
		LastSnapshotPath: snap,
	}
	tree := RenderTree(s)
	tree.Rev = 1
	if err := tree.Validate(); err != nil {
		t.Fatalf("tree invalid: %v", err)
	}
	openBtn := findNodeByID(tree.Root, "btn_open_out_dir")
	if openBtn == nil {
		t.Fatalf("expected btn_open_out_dir")
	}
	obp, _ := pluginapi.DecodeProps[pluginapi.UIButtonProps](*openBtn)
	if obp.ShellAction != pluginapi.ShellActionOpenFolder || obp.ShellPath != dir {
		t.Fatalf("unexpected open_out_dir props: %+v", obp)
	}
	revBtn := findNodeByID(tree.Root, "btn_reveal_last")
	if revBtn == nil {
		t.Fatalf("expected btn_reveal_last from LastSnapshotPath")
	}
	rbp, _ := pluginapi.DecodeProps[pluginapi.UIButtonProps](*revBtn)
	if rbp.ShellAction != pluginapi.ShellActionReveal || rbp.ShellPath != snap {
		t.Fatalf("unexpected btn_reveal_last props: %+v", rbp)
	}
}

func TestQueueLogsRedactURLTitles(t *testing.T) {
	var buf bytes.Buffer
	logger := pluginapi.NewLogger(&buf, nil)
	mgr := queue.NewManager(nil)
	mgr.SetLogger(logger)

	mgr.Add("", "https://user:pass@example.com/watch?v=1&token=supersecret", "label", "preset", engine.CommandOptions{})
	logged := buf.String()
	if strings.Contains(logged, "supersecret") || strings.Contains(logged, "user:pass") {
		t.Fatalf("expected URL secrets redacted from queue log, got %s", logged)
	}
}

func findNodeByID(n pluginapi.UINode, id string) *pluginapi.UINode {
	if n.ID == id {
		return &n
	}
	for _, ch := range n.Children {
		if found := findNodeByID(ch, id); found != nil {
			return found
		}
	}
	return nil
}
