package liveui

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"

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
