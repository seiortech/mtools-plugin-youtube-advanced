package liveui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

type stubDiscoverer struct {
	cands []bindiscover.Candidate
	delay time.Duration
}

func (s *stubDiscoverer) Discover(ctx context.Context, _ bindiscover.Spec) []bindiscover.Candidate {
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return nil
		}
	}
	return s.cands
}

func waitDetectIdle(t *testing.T, app *App) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		app.mu.Lock()
		busy := app.state.DetectingTarget != ""
		app.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for binary detect")
}

func TestAutoDetectYTDLPAndFFmpegZeroOneAndMultipleCandidates(t *testing.T) {
	dataDir := t.TempDir()
	settingsFile := filepath.Join(dataDir, "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"quality":"1080","download_dir":"/tmp/dl"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	app := NewApp(dataDir)
	defer func() { _ = app.Close(context.Background()) }()
	if _, err := app.Open(context.Background(), pluginapi.UIOpenParams{
		Settings: map[string]string{pluginapi.SettingPluginDataDir: dataDir},
	}, nil); err != nil {
		t.Fatalf("Open: %v", err)
	}

	// 0 candidates -> error guidance, modal stays closed
	sd := &stubDiscoverer{}
	app.SetDiscoverer(sd)
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_detect_ytdlp", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitDetectIdle(t, app)
	app.mu.Lock()
	if app.state.DetectModalOpen || !strings.Contains(app.state.ErrorMsg, "No yt-dlp") {
		app.mu.Unlock()
		t.Fatalf("expected zero-match guidance, got modal=%v err=%q", app.state.DetectModalOpen, app.state.ErrorMsg)
	}
	app.mu.Unlock()

	// 1 candidate -> auto-applied and persisted without clobbering quality
	oneYTDLP := filepath.Join(t.TempDir(), "yt-dlp")
	if err := os.WriteFile(oneYTDLP, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	sd.cands = []bindiscover.Candidate{{Path: oneYTDLP, Source: bindiscover.SourceWinGet, Version: "2025.01"}}
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_detect_ytdlp_settings", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitDetectIdle(t, app)
	app.mu.Lock()
	if app.state.Settings["binary_path"] != filepath.Clean(oneYTDLP) {
		app.mu.Unlock()
		t.Fatalf("expected binary_path=%q, got %q", oneYTDLP, app.state.Settings["binary_path"])
	}
	app.mu.Unlock()

	rawSettings, err := os.ReadFile(settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawSettings, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["quality"] != "1080" || parsed["binary_path"] != filepath.Clean(oneYTDLP) {
		t.Fatalf("unexpected settings.json: %v", parsed)
	}

	// >1 candidates (with >128B path and duplicate label) -> picker modal opens, select & apply
	longDir := filepath.Join(t.TempDir(), strings.Repeat("segment_", 18))
	if err := os.MkdirAll(longDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ff1 := filepath.Join(longDir, "ffmpeg1")
	ff2 := filepath.Join(longDir, "ffmpeg2")
	_ = os.WriteFile(ff1, []byte("1"), 0o755)
	_ = os.WriteFile(ff2, []byte("2"), 0o755)
	sd.cands = []bindiscover.Candidate{
		{Path: ff1, Source: bindiscover.SourceScoop, Version: "7.1"},
		{Path: ff2, Source: bindiscover.SourceScoop, Version: "7.1"},
	}
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_detect_ffmpeg", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitDetectIdle(t, app)
	app.mu.Lock()
	if !app.state.DetectModalOpen || app.state.DetectModalTarget != "ffmpeg" {
		app.mu.Unlock()
		t.Fatalf("expected ffmpeg detect modal open")
	}
	tree := RenderTree(app.state)
	tree.Rev = 1
	app.mu.Unlock()
	if err := tree.Validate(); err != nil {
		t.Fatalf("detect modal tree invalid: %v", err)
	}

	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "detect_binary_select", Kind: pluginapi.UIEventSelect, Value: "1"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_detect_apply", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	if app.state.DetectModalOpen || app.state.Settings["ffmpeg_path"] != filepath.Clean(ff2) {
		app.mu.Unlock()
		t.Fatalf("expected ffmpeg_path=%q, got %q", ff2, app.state.Settings["ffmpeg_path"])
	}
	app.mu.Unlock()
}

func TestAutoDetectTimeoutUnfreezesUI(t *testing.T) {
	dataDir := t.TempDir()
	app := NewApp(dataDir)
	defer func() { _ = app.Close(context.Background()) }()
	app.SetDetectTimeout(30 * time.Millisecond)
	app.SetDiscoverer(&stubDiscoverer{delay: 500 * time.Millisecond})

	if _, err := app.Open(context.Background(), pluginapi.UIOpenParams{
		Settings: map[string]string{pluginapi.SettingPluginDataDir: dataDir},
	}, nil); err != nil {
		t.Fatal(err)
	}

	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_detect_ytdlp", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatal(err)
	}
	waitDetectIdle(t, app)
	app.mu.Lock()
	if app.state.DetectingTarget != "" || !strings.Contains(app.state.ErrorMsg, "timed out") {
		app.mu.Unlock()
		t.Fatalf("expected timeout error and unfrozen UI, got target=%q err=%q", app.state.DetectingTarget, app.state.ErrorMsg)
	}
	app.mu.Unlock()
}
