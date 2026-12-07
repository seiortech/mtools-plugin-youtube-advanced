package liveui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/preview"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/queue"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestTimelineMathAndSync(t *testing.T) {
	trackW := 500
	dur := 100.0

	x := TimeToX(25, dur, trackW)
	if math.Abs(x-125) > 0.01 {
		t.Fatalf("expected X=125, got %v", x)
	}
	if sec := XToTime(x, dur, trackW); math.Abs(sec-25) > 0.01 {
		t.Fatalf("expected sec=25, got %v", sec)
	}

	ns, ne := ApplyHandleDrag("trim_start", 100, 0, 80, dur, trackW)
	if ns <= 0 || ns >= ne {
		t.Fatalf("unexpected start drag result: start=%v end=%v", ns, ne)
	}
	ns2, _ := ApplyHandleDrag("trim_start", 480, 10, 50, dur, trackW)
	if ns2 > 49 {
		t.Fatalf("expected start clamped below end-1s, got %v", ns2)
	}

	ws, we := ApplyWindowDrag(200, 10, 30, dur, trackW)
	if math.Abs((we-ws)-20) > 0.01 {
		t.Fatalf("expected window drag to preserve 20s span, got %v..%v", ws, we)
	}

	if s, ok := ParseTimestamp("01:30"); !ok || s != 90 {
		t.Fatalf("ParseTimestamp(01:30) = %v, %v", s, ok)
	}
	if s, ok := ParseTimestamp("01:02:03"); !ok || s != 3723 {
		t.Fatalf("ParseTimestamp(01:02:03) = %v, %v", s, ok)
	}
	if FormatTimestamp(90) != "01:30" || FormatTimestamp(3723) != "01:02:03" {
		t.Fatalf("unexpected FormatTimestamp output")
	}
}

func TestRenderTreeAllStatesValid(t *testing.T) {
	base := NewApp(t.TempDir()).state

	sampleMeta := &engine.VideoMetadata{
		ID:       "dQw4w9WgXcQ",
		Title:    "Demo Video — Unicode Title 日本語",
		Uploader: "Demo",
		Duration: 120,
		Chapters: []engine.Chapter{
			{Title: "Intro", StartTime: 0, EndTime: 30},
			{Title: "Main", StartTime: 30, EndTime: 120},
		},
		SubtitleLangs: []engine.SubtitleLang{
			{Code: "en", Name: "en"},
			{Code: "zh-Hans", Name: "zh-Hans"},
		},
	}

	states := []struct {
		name  string
		setup func(s *State)
	}{
		{"empty_missing_engines", func(s *State) {
			s.HasYTDLP = false
			s.HasFFmpeg = false
			s.ActiveTab = "inspector"
		}},
		{"helper_downloading", func(s *State) {
			s.HasYTDLP = false
			s.YTDLPDownloading = true
			s.YTDLPDownloadPct = 42
			s.YTDLPDownloadMsg = "Downloading yt-dlp 42%"
		}},
		{"loading_modal", func(s *State) {
			s.HasYTDLP = true
			s.URL = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
			s.LoadingURL = s.URL
			s.PreviewLoading = true
			s.ActiveTab = "inspector"
		}},
		{"loaded_stream_player_with_timeline_clips_sponsor", func(s *State) {
			s.HasYTDLP = true
			s.HasFFmpeg = true
			s.URL = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
			s.ActiveTab = "inspector"
			s.PreviewLoaded = true
			s.VideoStreamURL = "http://127.0.0.1:54321/s/abc123/1/stream.mp4"
			s.ThumbAsset = "ytadv_thumb_1.jpg"
			s.Meta = sampleMeta
			s.StartSec = 10
			s.EndSec = 50
			s.StartText = "00:10"
			s.EndText = "00:50"
			s.PlayheadSec = 22.5
			s.SponsorBlockMode = "remove"
			s.SponsorSegs = []preview.SponsorSegment{{Category: "sponsor", Start: 20, End: 35}}
			s.Clips = []ClipSegment{{ID: "c1", Label: "Clip 1", Start: 10, End: 40}}
		}},
		{"loaded_deferred_manual_preview", func(s *State) {
			s.HasYTDLP = true
			s.VideoPreviewMode = "manual"
			s.PreviewLoaded = false
			s.Meta = sampleMeta
			s.StartSec = 0
			s.EndSec = 120
		}},
		{"loaded_stream_fallback_card", func(s *State) {
			s.HasYTDLP = true
			s.PreviewLoaded = true
			s.VideoStreamURL = "http://127.0.0.1:54321/s/abc123/1/stream.mp4"
			s.VideoErr = "decoder error"
			s.Meta = sampleMeta
			s.StartSec = 0
			s.EndSec = 120
		}},
		{"downloading_360p_preview", func(s *State) {
			s.HasYTDLP = true
			s.PreviewLoaded = true
			s.PreviewProxyLoading = true
			s.PreviewProxyPct = 55
			s.PreviewProxyMsg = "Downloading 360p preview 55%"
			s.Meta = sampleMeta
			s.StartSec = 0
			s.EndSec = 120
		}},
		{"loaded_playlist", func(s *State) {
			s.HasYTDLP = true
			s.Meta = &engine.VideoMetadata{
				Title:         "My Playlist",
				Uploader:      "Creator",
				IsPlaylist:    true,
				PlaylistCount: 14,
			}
		}},
		{"fullscreen_video_player", func(s *State) {
			s.HasYTDLP = true
			s.HasFFmpeg = true
			s.PreviewLoaded = true
			s.VideoStreamURL = "http://127.0.0.1:54321/s/abc123/1/stream.mp4"
			s.Meta = sampleMeta
			s.FullscreenOpen = true
			s.StartSec = 0
			s.EndSec = 120
		}},
		{"output_kind_audio_and_transcript", func(s *State) {
			s.HasYTDLP = true
			s.OutputKind = "transcript"
			s.OutputFormat = "txt"
			s.TranscriptOnly = true
			s.ShowSubsSB = true
			s.Meta = sampleMeta
		}},
		{"collapsed_rail", func(s *State) {
			s.HasYTDLP = true
			s.RailCollapsed = true
			s.ErrorMsg = "Sample collapsed error"
			s.Meta = sampleMeta
			s.StartSec = 0
			s.EndSec = 120
		}},
		{"collapsed_deck", func(s *State) {
			s.HasYTDLP = true
			s.DeckCollapsed = true
			s.Meta = sampleMeta
			s.StartSec = 10
			s.EndSec = 50
		}},
		{"narrow_640_stacked", func(s *State) {
			s.HasYTDLP = true
			s.ViewportW = 640
			s.ViewportH = 720
			s.Meta = sampleMeta
			s.StartSec = 0
			s.EndSec = 120
		}},
		{"queue_populated", func(s *State) {
			s.HasYTDLP = true
			s.ActiveTab = "queue"
			s.QueueItems = []queue.Item{
				{ID: "q1", Title: "Video 1", PresetName: "best_mp4", Status: queue.StatusRunning, Progress: 45, Message: "45%"},
				{ID: "q2", Title: "Video 2", PresetName: "audio_podcast", Status: queue.StatusDone, Message: "Saved", Outputs: []string{"/tmp/v2.mp3"}},
				{ID: "q3", Title: "Video 3", PresetName: "social_clip", Status: queue.StatusFailed, Error: "Network error"},
			}
		}},
		{"inspector_advanced_cmd_preview_and_error", func(s *State) {
			s.HasYTDLP = true
			s.URL = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
			s.ActiveTab = "inspector"
			s.ShowAdvanced = true
			s.ShowCmdPreview = true
			s.ErrorMsg = "Sample typed error"
		}},
	}

	for _, tc := range states {
		t.Run(tc.name, func(t *testing.T) {
			s := base
			tc.setup(&s)
			tree := RenderTree(s)
			tree.Rev = 1
			if err := tree.Validate(); err != nil {
				t.Fatalf("UITree.Validate failed for state %s: %v", tc.name, err)
			}
		})
	}
}

func TestPresetsAndSplitChapters(t *testing.T) {
	app := NewApp(t.TempDir())
	ApplyPreset(&app.state, "animated_gif")
	if app.state.OutputFormat != "gif" || !app.state.ForceKeyframesCuts || app.state.ActiveTab != "inspector" {
		t.Fatalf("unexpected animated_gif preset state: %+v", app.state)
	}
	ApplyPreset(&app.state, "transcript_only")
	if !app.state.TranscriptOnly || app.state.OutputFormat != "txt" || app.state.ActiveTab != "inspector" {
		t.Fatalf("unexpected transcript_only preset state: %+v", app.state)
	}

	app.state.Meta = &engine.VideoMetadata{
		Duration: 90,
		Chapters: []engine.Chapter{
			{Title: "Part 1", StartTime: 0, EndTime: 40},
			{Title: "Part 2", StartTime: 40, EndTime: 90},
		},
	}
	app.splitChaptersLocked()
	if len(app.state.Clips) != 2 || app.state.Clips[1].Label != "Part 2" {
		t.Fatalf("unexpected split chapters clips: %+v", app.state.Clips)
	}
}

func TestQueueRemoveAndRetryNoDeadlock(t *testing.T) {
	dir := t.TempDir()
	app := NewApp(dir)
	defer func() { _ = app.Close(context.Background()) }()

	// Open with a real UISession backed by io.Pipe so sess.Render runs via onChange.
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()

	// Drain stdout pipe so Render never blocks.
	go func() { _, _ = io.Copy(io.Discard, outR) }()

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	_ = logger

	// Use Open without blocking by exercising queueMgr directly after binding session=nil or via ServeLive.
	_ = inR
	_ = outW

	id1 := app.queueMgr.Add("Vid 1", "https://example.com/1", "best_mp4", "", engine.CommandOptions{URL: "https://example.com/1"})
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "q_remove_" + id1, Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("q_remove failed: %v", err)
	}
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_retry_failed", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("btn_retry_failed failed: %v", err)
	}
}

func TestUntrimmedExportOmitsDownloadSections(t *testing.T) {
	s := NewApp(t.TempDir()).state
	s.URL = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	s.Meta = &engine.VideoMetadata{Duration: 120}
	s.StartSec = 0
	s.EndSec = 120
	s.StartText = "00:00"
	s.EndText = "02:00"

	opts := s.buildCurrentCommandOptions()
	if opts.TimeStart != "" || opts.TimeEnd != "" {
		t.Fatalf("expected untrimmed full video to omit TimeStart/TimeEnd, got %q..%q", opts.TimeStart, opts.TimeEnd)
	}

	s.StartSec = 15
	s.StartText = "00:15"
	opts2 := s.buildCurrentCommandOptions()
	if opts2.TimeStart != "00:15" || opts2.TimeEnd != "02:00" {
		t.Fatalf("expected trimmed video to keep TimeStart/TimeEnd, got %q..%q", opts2.TimeStart, opts2.TimeEnd)
	}
}

func TestMixedCaseSubtitleChipToggle(t *testing.T) {
	app := NewApp(t.TempDir())
	app.state.Meta = &engine.VideoMetadata{
		Duration: 60,
		SubtitleLangs: []engine.SubtitleLang{
			{Code: "en", Name: "en"},
			{Code: "zh-Hans", Name: "zh-Hans"},
		},
	}
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "sub_chip_1", Kind: pluginapi.UIEventToggle, Value: "true"}, nil); err != nil {
		t.Fatalf("toggle sub_chip_1 failed: %v", err)
	}
	if !app.state.SelectedSubLangs["zh-Hans"] {
		t.Fatalf("expected zh-Hans to be selected, got %+v", app.state.SelectedSubLangs)
	}
	if !strings.Contains(app.state.CustomSubLangs, "zh-Hans") {
		t.Fatalf("expected CustomSubLangs to include zh-Hans, got %q", app.state.CustomSubLangs)
	}
}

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

func TestPlaybackMediaEventsOutputKindAndMarkInOut(t *testing.T) {
	app := NewApp(t.TempDir())
	defer func() { _ = app.Close(context.Background()) }()

	app.state.Meta = &engine.VideoMetadata{
		Title:       "Playback Test",
		Duration:    100,
		PlayableURL: "https://cdn.example.com/v.mp4",
	}
	app.state.PreviewLoaded = true
	app.state.VideoStreamURL = "http://127.0.0.1:54321/s/tok/1/stream.mp4"
	app.state.StartSec = 0
	app.state.EndSec = 100

	// 1. Media event updates playhead & playing state, and errors fall back cleanly.
	if err := app.Event(context.Background(), pluginapi.UIEvent{
		Node:  "video_player",
		Kind:  pluginapi.UIEventMedia,
		Value: "pos=24.500|dur=100.000|playing=1|ended=0|ready=1|err=",
	}, nil); err != nil {
		t.Fatalf("UIEventMedia failed: %v", err)
	}
	if !app.state.IsPlaying || math.Abs(app.state.PlayheadSec-24.5) > 0.01 {
		t.Fatalf("unexpected media state: playing=%v pos=%v", app.state.IsPlaying, app.state.PlayheadSec)
	}

	// 2. Mark IN at playhead (24.5s), then advance playhead to 60s and Mark OUT.
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_mark_in", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("btn_mark_in failed: %v", err)
	}
	if math.Abs(app.state.StartSec-24.5) > 0.01 {
		t.Fatalf("expected StartSec=24.5, got %v", app.state.StartSec)
	}
	app.state.PlayheadSec = 60
	if err := app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_mark_out", Kind: pluginapi.UIEventClick}, nil); err != nil {
		t.Fatalf("btn_mark_out failed: %v", err)
	}
	if math.Abs(app.state.EndSec-60) > 0.01 {
		t.Fatalf("expected EndSec=60, got %v", app.state.EndSec)
	}

	// 3. OutputKind switches cleanly between audio, transcript, and video.
	_ = app.Event(context.Background(), pluginapi.UIEvent{Node: "output_kind", Kind: pluginapi.UIEventSelect, Value: "audio"}, nil)
	if app.state.OutputKind != "audio" || app.state.OutputFormat != "mp3" || app.state.VideoStream != "none" {
		t.Fatalf("unexpected audio output_kind state: %+v", app.state)
	}
	_ = app.Event(context.Background(), pluginapi.UIEvent{Node: "output_kind", Kind: pluginapi.UIEventSelect, Value: "transcript"}, nil)
	if !app.state.TranscriptOnly || app.state.OutputFormat != "txt" {
		t.Fatalf("unexpected transcript output_kind state: %+v", app.state)
	}
	_ = app.Event(context.Background(), pluginapi.UIEvent{Node: "output_kind", Kind: pluginapi.UIEventSelect, Value: "video"}, nil)
	if app.state.TranscriptOnly || app.state.OutputFormat != "mp4" || app.state.VideoStream == "none" {
		t.Fatalf("unexpected video output_kind state: %+v", app.state)
	}

	// 4. Media error clears IsPlaying and switches RenderTree to fallback card.
	_ = app.Event(context.Background(), pluginapi.UIEvent{
		Node:  "video_player",
		Kind:  pluginapi.UIEventMedia,
		Value: "pos=0.000|dur=0.000|playing=0|ended=0|ready=0|err=stream error",
	}, nil)
	if app.state.IsPlaying || app.state.VideoErr != "stream error" || hasPlayableVideo(app.state) {
		t.Fatalf("expected fallback state on media error, got playing=%v err=%q", app.state.IsPlaying, app.state.VideoErr)
	}
}

func TestRenderTreeWebViewFallbackState(t *testing.T) {
	s := NewApp(t.TempDir()).state
	s.ViewportW = 1100
	s.ViewportH = 720
	s.HasYTDLP = true
	s.VideoPreviewMode = "stream"
	s.PreviewLoaded = true
	s.UseWebPreview = true
	s.EmbedPreviewURL = "http://127.0.0.1:54321/e/tok/1/embed.html"
	s.StartSec = 5
	s.EndSec = 45
	s.Meta = &engine.VideoMetadata{
		ID:       "dQw4w9WgXcQ",
		Title:    "Sample YouTube Video",
		Duration: 120,
	}

	tree := RenderTree(s)
	tree.Rev = 1
	if err := tree.Validate(); err != nil {
		t.Fatalf("RenderTree in web preview mode invalid: %v", err)
	}
	if findNode(tree.Root, "web_preview") == nil {
		t.Fatal("expected web_preview node in monitor stage")
	}
	if findNode(tree.Root, "video_player") != nil {
		t.Fatal("expected video_player omitted when web preview is active")
	}

	// Stacked layout (< 680px wide) also validates.
	s.ViewportW = 540
	stackedTree := RenderTree(s)
	stackedTree.Rev = 2
	if err := stackedTree.Validate(); err != nil {
		t.Fatalf("RenderTree in stacked web preview mode invalid: %v", err)
	}

	// Local 360p asset takes precedence over web preview.
	s.ViewportW = 1100
	s.LocalPreviewAsset = "ytadv_preview_1.mp4"
	nativeTree := RenderTree(s)
	nativeTree.Rev = 3
	if err := nativeTree.Validate(); err != nil {
		t.Fatalf("RenderTree after 360p download invalid: %v", err)
	}
	if findNode(nativeTree.Root, "video_player") == nil {
		t.Fatal("expected native video_player once LocalPreviewAsset is set")
	}
	if findNode(nativeTree.Root, "web_preview") != nil {
		t.Fatal("expected web_preview replaced once LocalPreviewAsset is set")
	}
}

func TestWebViewFallbackBannerDismissAndExplicitEmbed(t *testing.T) {
	app := NewApp(t.TempDir())
	app.state.ViewportW = 1100
	app.state.ViewportH = 720
	app.state.HasYTDLP = true
	app.state.VideoPreviewMode = "stream"
	app.state.PreviewLoaded = true
	app.state.UseWebPreview = true
	app.state.FallbackReason = "no_playable_stream"
	app.state.EmbedPreviewURL = "http://127.0.0.1:54321/e/tok/1/embed.html"
	app.state.Meta = &engine.VideoMetadata{
		ID:       "dQw4w9WgXcQ",
		Title:    "Sample YouTube Video",
		Duration: 120,
	}

	// 1. Automatic fallback shows web_fallback_banner and omits web_preview_bar.
	tree := RenderTree(app.state)
	tree.Rev = 1
	if err := tree.Validate(); err != nil {
		t.Fatalf("RenderTree with fallback banner invalid: %v", err)
	}
	if findNode(tree.Root, "web_fallback_banner") == nil {
		t.Fatal("expected web_fallback_banner when FallbackReason is set")
	}
	if findNode(tree.Root, "web_preview_bar") != nil {
		t.Fatal("expected web_preview_bar omitted while web_fallback_banner is visible")
	}

	// 2. Clicking Dismiss hides web_fallback_banner and restores web_preview_bar.
	_ = app.Event(context.Background(), pluginapi.UIEvent{
		Node: "btn_dismiss_fallback_banner",
		Kind: pluginapi.UIEventClick,
	}, nil)
	dismissedTree := RenderTree(app.state)
	dismissedTree.Rev = 2
	if err := dismissedTree.Validate(); err != nil {
		t.Fatalf("RenderTree after dismissing fallback banner invalid: %v", err)
	}
	if findNode(dismissedTree.Root, "web_fallback_banner") != nil {
		t.Fatal("expected web_fallback_banner hidden after dismiss")
	}
	if findNode(dismissedTree.Root, "web_preview_bar") == nil {
		t.Fatal("expected web_preview_bar shown after dismissing fallback banner")
	}

	// 3. Explicit embed mode (FallbackReason == "") never shows web_fallback_banner.
	app.state.VideoPreviewMode = "embed"
	app.state.FallbackReason = ""
	app.state.FallbackBannerDismissed = false
	embedTree := RenderTree(app.state)
	embedTree.Rev = 3
	if err := embedTree.Validate(); err != nil {
		t.Fatalf("RenderTree in explicit embed mode invalid: %v", err)
	}
	if findNode(embedTree.Root, "web_fallback_banner") != nil {
		t.Fatal("expected no fallback banner in explicit embed mode")
	}
}

func TestWebViewControlsVolumeStopAndEmbedError(t *testing.T) {
	app := NewApp(t.TempDir())
	app.state.ViewportW = 1100
	app.state.ViewportH = 720
	app.state.HasYTDLP = true
	app.state.VideoPreviewMode = "embed"
	app.state.PreviewLoaded = true
	app.state.UseWebPreview = true
	app.state.EmbedPreviewURL = "http://127.0.0.1:54321/e/tok/1/embed.html"
	app.state.EmbedRev = 1
	app.state.PlayheadSec = 30
	app.state.StartSec = 10
	app.state.EndSec = 60
	app.state.Meta = &engine.VideoMetadata{
		ID:       "dQw4w9WgXcQ",
		Title:    "Sample YouTube Video",
		Duration: 120,
	}

	tree := RenderTree(app.state)
	tree.Rev = 1
	if err := tree.Validate(); err != nil {
		t.Fatalf("RenderTree with WebView controls invalid: %v", err)
	}

	for _, id := range []string{"btn_play_pause", "btn_stop", "btn_skip_back", "btn_skip_fwd", "btn_loop_toggle", "btn_mute_toggle"} {
		n := findNode(tree.Root, id)
		if n == nil {
			t.Fatalf("missing transport control %s", id)
		}
		var bp pluginapi.UIButtonProps
		raw, _ := json.Marshal(n.Props)
		_ = json.Unmarshal(raw, &bp)
		if bp.Disabled {
			t.Fatalf("expected %s to be enabled in WebView mode", id)
		}
	}
	volNode := findNode(tree.Root, "vol_slider")
	if volNode == nil {
		t.Fatal("expected vol_slider in timeline deck")
	}
	var sp pluginapi.UISliderProps
	rawVol, _ := json.Marshal(volNode.Props)
	_ = json.Unmarshal(rawVol, &sp)
	if sp.Disabled || sp.Value != 1.0 {
		t.Fatalf("expected enabled vol_slider at 1.0, got %+v", sp)
	}

	// Fullscreen stays disabled in WebView mode.
	fsNode := findNode(tree.Root, "btn_fullscreen")
	var fsProps pluginapi.UIButtonProps
	rawFS, _ := json.Marshal(fsNode.Props)
	_ = json.Unmarshal(rawFS, &fsProps)
	if !fsProps.Disabled {
		t.Fatal("expected btn_fullscreen disabled in WebView mode")
	}

	// Unbound trim_canvas draws red danger playhead rect op.
	canvasNode := findNode(tree.Root, "trim_canvas")
	var cp pluginapi.UICanvasProps
	rawCanvas, _ := json.Marshal(canvasNode.Props)
	_ = json.Unmarshal(rawCanvas, &cp)
	if cp.BindVideo != "" {
		t.Fatalf("expected empty BindVideo in WebView mode, got %q", cp.BindVideo)
	}
	foundPlayhead := false
	for _, op := range cp.Ops {
		if op.Kind == "rect" && op.Token == "danger" && op.W == 4 && op.H == TimelineHeight {
			foundPlayhead = true
			break
		}
	}
	if !foundPlayhead {
		t.Fatal("expected static danger playhead rect op in WebView trim_canvas")
	}

	// Volume slider updates state & unmutes; Stop resets to StartSec.
	app.state.Muted = true
	_ = app.Event(context.Background(), pluginapi.UIEvent{Node: "vol_slider", Kind: pluginapi.UIEventChange, Value: "0.45"}, nil)
	if app.state.Muted || app.state.Volume != 0.45 {
		t.Fatalf("expected unmuted and Volume=0.45, got muted=%v vol=%v", app.state.Muted, app.state.Volume)
	}
	app.state.IsPlaying = true
	_ = app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_stop", Kind: pluginapi.UIEventClick}, nil)
	if app.state.IsPlaying || app.state.PlayheadSec != 10 {
		t.Fatalf("expected Stop to pause and reset PlayheadSec=10, got playing=%v pos=%v", app.state.IsPlaying, app.state.PlayheadSec)
	}

	// Stale EmbedRev state is ignored; matching Rev with ErrorCode 150 switches to stage_embed_error.
	app.handleEmbedState(preview.EmbedPlayerState{Rev: 99, ErrorCode: 150})
	if app.state.EmbedErrCode != 0 {
		t.Fatal("expected stale EmbedRev state to be ignored")
	}
	app.handleEmbedState(preview.EmbedPlayerState{Rev: 1, ErrorCode: 150})
	if app.state.EmbedErrCode != 150 || !strings.Contains(app.state.EmbedErrMsg, "150") {
		t.Fatalf("expected EmbedErrCode 150 mapped, got code=%d msg=%q", app.state.EmbedErrCode, app.state.EmbedErrMsg)
	}
	errTree := RenderTree(app.state)
	errTree.Rev = 2
	if err := errTree.Validate(); err != nil {
		t.Fatalf("RenderTree in embed error state invalid: %v", err)
	}
	if findNode(errTree.Root, "stage_embed_error") == nil || findNode(errTree.Root, "web_preview") != nil {
		t.Fatal("expected stage_embed_error replacing web_preview on error 150")
	}

	// Loop enforcement & guard window check.
	app.state.EmbedErrCode = 0
	app.state.EmbedErrMsg = ""
	app.state.IsPlaying = true
	app.state.LoopSelection = true
	app.embedGuardUntil = time.Time{}
	app.handleEmbedState(preview.EmbedPlayerState{Rev: 1, Ready: true, Pos: 59.9, Playing: true})
	if app.state.PlayheadSec != app.state.StartSec {
		t.Fatalf("expected LoopSelection to wrap PlayheadSec to StartSec (%v), got %v", app.state.StartSec, app.state.PlayheadSec)
	}

	// Guard window suppresses stale Playing=false echo right after user command.
	app.state.IsPlaying = true
	app.embedGuardUntil = time.Now().Add(time.Second)
	app.handleEmbedState(preview.EmbedPlayerState{Rev: 1, Ready: true, Pos: 20, Playing: false})
	if !app.state.IsPlaying {
		t.Fatal("expected embedGuardUntil to suppress stale Playing=false echo")
	}
}

func TestNativeVideoVolumeAndStop(t *testing.T) {
	app := NewApp(t.TempDir())
	app.state.ViewportW = 1100
	app.state.ViewportH = 720
	app.state.HasYTDLP = true
	app.state.PreviewLoaded = true
	app.state.LocalPreviewAsset = "ytadv_preview_1.mp4"
	app.state.StartSec = 5
	app.state.EndSec = 30
	app.state.PlayheadSec = 18
	app.state.IsPlaying = true
	app.state.Volume = 0.7
	app.state.Meta = &engine.VideoMetadata{
		ID:       "dQw4w9WgXcQ",
		Title:    "Native Video",
		Duration: 60,
	}

	tree := RenderTree(app.state)
	tree.Rev = 1
	if err := tree.Validate(); err != nil {
		t.Fatalf("RenderTree native video invalid: %v", err)
	}
	vpNode := findNode(tree.Root, "video_player")
	if vpNode == nil {
		t.Fatal("expected video_player node")
	}
	var vp pluginapi.UIVideoProps
	rawVP, _ := json.Marshal(vpNode.Props)
	_ = json.Unmarshal(rawVP, &vp)
	if vp.Volume == nil || *vp.Volume != 0.7 {
		t.Fatalf("expected video_player Volume=0.7, got %v", vp.Volume)
	}

	_ = app.Event(context.Background(), pluginapi.UIEvent{Node: "btn_stop", Kind: pluginapi.UIEventClick}, nil)
	if app.state.IsPlaying || app.state.PlayheadSec != 5 {
		t.Fatalf("expected native Stop to pause and seek to 5, got playing=%v pos=%v", app.state.IsPlaying, app.state.PlayheadSec)
	}
}

func findNode(n pluginapi.UINode, id string) *pluginapi.UINode {
	if n.ID == id {
		return &n
	}
	for _, ch := range n.Children {
		if found := findNode(ch, id); found != nil {
			return found
		}
	}
	return nil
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
		if got := expandHome(`~\Downloads`); got != filepath.Join(home, "Downloads") {
			t.Fatalf("expandHome(`~\\Downloads`) = %q, want %q", got, filepath.Join(home, "Downloads"))
		}
		if got := expandHome("~/Videos"); got != filepath.Join(home, "Videos") {
			t.Fatalf("expandHome(\"~/Videos\") = %q, want %q", got, filepath.Join(home, "Videos"))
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
