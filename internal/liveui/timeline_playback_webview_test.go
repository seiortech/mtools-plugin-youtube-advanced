package liveui

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/preview"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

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
