package liveui

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/queue"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestSettingsHotReloadAndLiveUICloser(t *testing.T) {
	dir := t.TempDir()
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MTOOLS_UI_ASSETS", assetsDir)

	// Create a stale asset file to verify Close cleans it up.
	stale := filepath.Join(assetsDir, "ytadv_strip_1.jpg")
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	settingsFile := filepath.Join(dir, "plugin_settings.json")
	appSettingsFile := filepath.Join(dir, "app_settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"download_dir":"`+filepath.ToSlash(dir)+`","storyboard_preview":"false"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(appSettingsFile, []byte(`{"log_level":"debug"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	app := NewApp(dir)
	_, err := app.Open(context.Background(), pluginapi.UIOpenParams{
		Viewport: pluginapi.UIViewport{Width: 1100, Height: 760},
		Settings: map[string]string{
			"settings_file":     settingsFile,
			"app_settings_file": appSettingsFile,
		},
	}, nil)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if app.state.StoryboardPreview {
		t.Fatal("expected StoryboardPreview=false from settings file")
	}

	// Update settings file and fire settings change event.
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(settingsFile, []byte(`{"download_dir":"`+filepath.ToSlash(dir)+`","storyboard_preview":"true"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "settings", Kind: pluginapi.UIEventChange}, nil); err != nil {
		t.Fatalf("settings change event failed: %v", err)
	}
	if !app.state.StoryboardPreview {
		t.Fatal("expected StoryboardPreview=true after hot reload")
	}

	if err := app.Close(context.Background()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected Close to remove ytadv_ asset, stat err=%v", err)
	}
}

func TestCollectJobSubtitleOutputsIgnoresUnrelated(t *testing.T) {
	dir := t.TempDir()
	unrelated := filepath.Join(dir, "unrelated_old.vtt")
	if err := os.WriteFile(unrelated, []byte("WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nOld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshotSubtitleMtimes(dir)

	time.Sleep(15 * time.Millisecond)
	jobSub := filepath.Join(dir, "new_video.en.vtt")
	if err := os.WriteFile(jobSub, []byte("WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nNew\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := collectJobSubtitleOutputs(nil, dir, before)
	if len(got) != 1 || got[0] != jobSub {
		t.Fatalf("expected only %s, got %v", jobSub, got)
	}
}

func TestStructuredLogsJSONShape(t *testing.T) {
	var buf bytes.Buffer
	l := slog.New(slog.NewJSONHandler(&buf, nil))
	app := NewApp(t.TempDir())
	app.logger = l
	app.queueMgr.SetLogger(l)
	app.queueMgr.Add("Test", "https://example.com/v", "best_mp4", "", engine.CommandOptions{URL: "https://example.com/v"})

	var entry map[string]any
	if err := json.Unmarshal(bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))[0], &entry); err != nil {
		t.Fatalf("expected valid JSON log line: %v (%s)", err, buf.String())
	}
	if entry["component"] != "queue" {
		t.Fatalf("expected component=queue, got %v", entry["component"])
	}
}

func TestRevealButtonsSafeShellPathValidation(t *testing.T) {
	dir := t.TempDir()
	uncleanAbs := filepath.Join(dir, "sub") + string(filepath.Separator) + ".." + string(filepath.Separator) + "video.mp4"
	cleanAbs := filepath.Clean(uncleanAbs)
	tooLongAbs := filepath.Join(dir, strings.Repeat("a", 1100)+".mp4")
	ctrlAbs := filepath.Join(dir, "bad\nname.mp4")

	app := NewApp(dir)
	app.state.HasYTDLP = true
	app.state.ActiveTab = "queue"
	app.state.QueueItems = []queue.Item{
		{ID: "rel", Title: "Relative", PresetName: "best_mp4", Status: queue.StatusDone, Outputs: []string{"relative/out.mp4"}},
		{ID: "long", Title: "Long", PresetName: "best_mp4", Status: queue.StatusDone, Outputs: []string{tooLongAbs}},
		{ID: "ctrl", Title: "Ctrl", PresetName: "best_mp4", Status: queue.StatusDone, Outputs: []string{ctrlAbs}},
		{ID: "unclean", Title: "Unclean", PresetName: "best_mp4", Status: queue.StatusDone, Outputs: []string{uncleanAbs}},
	}

	tree := RenderTree(app.state)
	tree.Rev = 1
	if err := tree.Validate(); err != nil {
		t.Fatalf("UITree.Validate failed with mixed queue output paths: %v", err)
	}

	for _, id := range []string{"q_reveal_rel", "q_reveal_long", "q_reveal_ctrl"} {
		if findNode(tree.Root, id) != nil {
			t.Fatalf("expected %s to be omitted for unsafe ShellPath", id)
		}
	}
	for _, id := range []string{"q_reveal_unclean", "btn_reveal_last"} {
		node := findNode(tree.Root, id)
		if node == nil {
			t.Fatalf("expected %s to render for cleanable absolute path", id)
		}
		props, err := pluginapi.DecodeProps[pluginapi.UIButtonProps](*node)
		if err != nil {
			t.Fatalf("DecodeProps(%s): %v", id, err)
		}
		if props.ShellAction != pluginapi.ShellActionReveal || props.ShellPath != cleanAbs {
			t.Fatalf("%s got ShellAction=%q ShellPath=%q, want %q %q", id, props.ShellAction, props.ShellPath, pluginapi.ShellActionReveal, cleanAbs)
		}
	}

	// Ensure btn_reveal_last is omitted (and tree validates) when last done output is invalid.
	app.state.QueueItems = []queue.Item{
		{ID: "only_long", Title: "Long", PresetName: "best_mp4", Status: queue.StatusDone, Outputs: []string{tooLongAbs}},
	}
	tree = RenderTree(app.state)
	tree.Rev = 2
	if err := tree.Validate(); err != nil {
		t.Fatalf("UITree.Validate failed for overlong last output: %v", err)
	}
	if findNode(tree.Root, "btn_reveal_last") != nil {
		t.Fatal("expected btn_reveal_last to be omitted for overlong path")
	}
}

func TestExpandHomeAndHostExpandedDownloadDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if got := ExpandHome(`~\Downloads`); got != filepath.Join(home, "Downloads") {
			t.Fatalf("ExpandHome(`~\\Downloads`) = %q, want %q", got, filepath.Join(home, "Downloads"))
		}
		if got := ExpandHome("~/Videos"); got != filepath.Join(home, "Videos") {
			t.Fatalf("ExpandHome(\"~/Videos\") = %q, want %q", got, filepath.Join(home, "Videos"))
		}
	}

	dir := t.TempDir()
	hostDownloads := filepath.Join(dir, "HostUser", "Downloads")
	settingsFile := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{"download_dir":"~/Downloads","storyboard_preview":"false"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	app := NewApp(dir)
	_, err = app.Open(context.Background(), pluginapi.UIOpenParams{
		Viewport: pluginapi.UIViewport{Width: 1100, Height: 760},
		Settings: map[string]string{
			"settings_file": settingsFile,
			"download_dir":  hostDownloads,
		},
	}, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = app.Close(context.Background()) }()

	if app.state.OutputDir != hostDownloads {
		t.Fatalf("OutputDir = %q, want host-expanded %q", app.state.OutputDir, hostDownloads)
	}
}
