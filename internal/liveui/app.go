package liveui

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/preview"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/queue"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	metaCacheTTL   = 5 * time.Minute
	metaCacheMax   = 32
	binaryCacheTTL = 5 * time.Second
	renderMinGap   = 80 * time.Millisecond
)

type cachedMeta struct {
	meta      *engine.VideoMetadata
	fetchedAt time.Time
}

type cachedBin struct {
	path      string
	err       error
	checkedAt time.Time
}

type State struct {
	ViewportW      int
	ViewportH      int
	ActiveTab      string // "inspector", "queue"
	RailWidth      float32
	RailCollapsed  bool
	DeckCollapsed  bool
	ShowSubsSB     bool
	ShowAdvanced   bool
	ShowCmdPreview bool
	FullscreenOpen bool

	// Helpers & settings
	Settings          map[string]string
	HasYTDLP          bool
	HasFFmpeg         bool
	YTDLPPath         string
	FFmpegPath        string
	OutputDir         string
	StoryboardPreview bool
	VideoPreviewMode  string // "stream", "manual", "off"
	YTDLPDownloading  bool
	YTDLPDownloadPct  float64
	YTDLPDownloadMsg  string
	FFmpegDownloading bool
	FFmpegDownloadPct float64
	FFmpegDownloadMsg string
	UpdatingYTDLP     bool

	// URL, Preview & Playback state
	URL                     string
	LoadingURL              string
	PreviewLoading          bool
	PreviewLoaded           bool
	StripLoading            bool
	PreviewError            string
	PreviewNote             string
	Meta                    *engine.VideoMetadata
	ThumbAsset              string
	StripAsset              string
	VideoStreamURL          string
	LocalPreviewAsset       string
	EmbedPreviewURL         string
	EmbedRev                uint64
	EmbedReady              bool
	EmbedErrCode            int
	EmbedErrMsg             string
	UseWebPreview           bool
	FallbackReason          string // "", "no_playable_stream", "stream_error"
	FallbackBannerDismissed bool
	PreviewProxyLoading     bool
	PreviewProxyPct         float64
	PreviewProxyMsg         string
	VideoErr                string
	AssetRev                uint64
	SponsorSegs             []preview.SponsorSegment

	PlayheadSec   float64
	SeekTargetSec float64
	IsPlaying     bool
	PlayEnded     bool
	Muted         bool
	Volume        float64
	LoopSelection bool
	PlaySeq       uint64
	SeekSeq       uint64

	// Trim & Cut List
	StartSec        float64
	EndSec          float64
	StartText       string
	EndText         string
	SelectedChapter string
	Clips           []ClipSegment
	NextClipID      int

	// Download options
	OutputKind          string // "video", "audio", "transcript"
	ActivePreset        string
	PlaylistItems       string
	VideoStream         string
	AudioStream         string
	OutputFormat        string
	AudioQuality        string
	FilenameTemplate    string
	ForceKeyframesCuts  bool
	SponsorBlockMode    string
	SponsorBlockCats    map[string]bool
	EmbedSubtitles      bool
	WriteAutoSubs       bool
	TranscriptOnly      bool
	SubFormat           string
	SelectedSubLangs    map[string]bool
	CustomSubLangs      string
	EmbedThumbnail      bool
	EmbedChapters       bool
	EmbedMetadata       bool
	CookiesBrowser      string
	CookiesFile         string
	ConcurrentFragments int
	ProxyURL            string
	RateLimit           string
	ParallelDownloads   int
	AutoRetry           bool
	ContinueOnError     bool

	// Queue & Status
	QueueItems   []queue.Item
	QueueRunning bool
	StatusMsg    string
	ErrorMsg     string
}

func (s State) isTrimmed() bool {
	if s.Meta != nil && s.Meta.Duration > 0 {
		return s.StartSec > 0.5 || s.EndSec < s.Meta.Duration-0.5
	}
	return strings.TrimSpace(s.StartText) != "" || strings.TrimSpace(s.EndText) != ""
}

func (s State) buildCurrentCommandOptions() engine.CommandOptions {
	opts := engine.CommandOptions{
		URL:                 strings.TrimSpace(s.URL),
		OutputDir:           s.OutputDir,
		FFmpegPath:          s.FFmpegPath,
		PlaylistItems:       s.PlaylistItems,
		VideoStream:         s.VideoStream,
		AudioStream:         s.AudioStream,
		OutputFormat:        s.OutputFormat,
		AudioQuality:        s.AudioQuality,
		FilenameTemplate:    s.FilenameTemplate,
		ForceKeyframesCuts:  s.ForceKeyframesCuts,
		SponsorBlockMode:    s.SponsorBlockMode,
		SponsorBlockCats:    strings.Join(selectedKeys(s.SponsorBlockCats), ","),
		EmbedSubtitles:      s.EmbedSubtitles,
		WriteAutoSubs:       s.WriteAutoSubs,
		SubLangs:            s.CustomSubLangs,
		TranscriptOnly:      s.TranscriptOnly,
		SubFormat:           s.SubFormat,
		EmbedThumbnail:      s.EmbedThumbnail,
		EmbedChapters:       s.EmbedChapters,
		EmbedMetadata:       s.EmbedMetadata,
		CookiesBrowser:      s.CookiesBrowser,
		CookiesFile:         s.CookiesFile,
		ConcurrentFragments: s.ConcurrentFragments,
		ProxyURL:            s.ProxyURL,
		RateLimit:           s.RateLimit,
		ContinueOnError:     s.ContinueOnError,
	}
	if s.isTrimmed() {
		opts.TimeStart = s.StartText
		opts.TimeEnd = s.EndText
	}
	return opts
}

type App struct {
	dataDir string

	mu                 sync.Mutex
	renderMu           sync.Mutex
	workers            sync.WaitGroup
	closeOnce          sync.Once
	closed             bool
	state              State
	session            *pluginapi.UISession
	logger             *slog.Logger
	assetsDir          string
	settingsFile       string
	settingsModTime    time.Time
	appSettingsFile    string
	appSettingsModTime time.Time
	lastDiskOutDir     string

	previewSeq         uint64
	previewCancel      context.CancelFunc
	assetCancel        context.CancelFunc
	previewProxyCancel context.CancelFunc
	sbCancel           context.CancelFunc
	ytdlCancel         context.CancelFunc
	ffdlCancel         context.CancelFunc
	updateCancel       context.CancelFunc
	lastRender         time.Time
	embedGuardUntil    time.Time
	lastEmbedRenderPos float64

	sbCache     *preview.StoryboardCache
	streamProxy *preview.StreamProxy
	queueMgr    *queue.Manager
	metaCache   map[string]cachedMeta
	ytCache     cachedBin
	ffCache     cachedBin
}

func NewApp(dataDir string) *App {
	a := &App{
		dataDir:     dataDir,
		sbCache:     preview.NewStoryboardCache(),
		streamProxy: preview.NewStreamProxy(nil),
		metaCache:   make(map[string]cachedMeta),
		state: State{
			ViewportW:           980,
			ViewportH:           720,
			ActiveTab:           "inspector",
			RailWidth:           320,
			StoryboardPreview:   true,
			VideoPreviewMode:    "stream",
			Volume:              1.0,
			OutputKind:          "video",
			ActivePreset:        "best_mp4",
			VideoStream:         "bestvideo[height<=1080]",
			AudioStream:         "bestaudio",
			OutputFormat:        "mp4",
			AudioQuality:        "192K",
			SponsorBlockMode:    "none",
			SponsorBlockCats:    map[string]bool{"sponsor": true},
			SelectedSubLangs:    map[string]bool{"en": true},
			CustomSubLangs:      "en",
			CookiesBrowser:      "none",
			ConcurrentFragments: 4,
			ParallelDownloads:   1,
			AutoRetry:           true,
			ContinueOnError:     true,
		},
	}
	a.queueMgr = queue.NewManager(func(force bool) {
		a.syncQueueAndRender(force)
	})
	if a.streamProxy != nil {
		a.streamProxy.SetEmbedStateHandler(a.handleEmbedState)
	}
	return a
}

func (a *App) loggerLocked() *slog.Logger {
	if a.logger != nil {
		return a.logger.With("component", "liveui")
	}
	if a.session != nil && a.session.Logger() != nil {
		return a.session.Logger().With("component", "liveui")
	}
	return pluginapi.DefaultLogger().With("component", "liveui")
}

func (a *App) workerCtxLocked() (context.Context, *slog.Logger) {
	log := a.loggerLocked()
	return pluginapi.WithLogger(context.Background(), log), log
}

func (a *App) Open(ctx context.Context, params pluginapi.UIOpenParams, session *pluginapi.UISession) (pluginapi.UITree, error) {
	a.mu.Lock()
	a.session = session
	if session != nil {
		a.assetsDir = session.AssetsDir()
		if l := session.Logger(); l != nil {
			a.logger = l
			if a.queueMgr != nil {
				a.queueMgr.SetLogger(l)
			}
			if a.streamProxy != nil {
				a.streamProxy.SetLogger(l)
			}
		}
	} else if envDir := strings.TrimSpace(os.Getenv("MTOOLS_UI_ASSETS")); envDir != "" {
		a.assetsDir = envDir
	}
	if params.Viewport.Width > 0 {
		a.state.ViewportW = params.Viewport.Width
	}
	if params.Viewport.Height > 0 {
		a.state.ViewportH = params.Viewport.Height
	}
	if sf := strings.TrimSpace(params.Settings["settings_file"]); sf != "" {
		a.settingsFile = sf
	} else if a.dataDir != "" {
		a.settingsFile = filepath.Join(a.dataDir, "settings.json")
	}
	if asf := strings.TrimSpace(params.Settings["app_settings_file"]); asf != "" {
		a.appSettingsFile = asf
	}
	a.applySettingsLocked(params.Settings, true)
	a.reloadSettingsFromDiskLocked(true)
	a.refreshHelpersLocked()
	log := a.loggerLocked()
	vw, vh := a.state.ViewportW, a.state.ViewportH
	tree := RenderTree(a.state)
	a.mu.Unlock()

	log.Info("Live UI opened", "viewport_w", vw, "viewport_h", vh)
	return tree, nil
}

// Close implements pluginapi.LiveUICloser for bounded worker/queue shutdown and asset cleanup.
func (a *App) Close(ctx context.Context) error {
	a.closeOnce.Do(func() {
		a.mu.Lock()
		a.closed = true
		log := a.loggerLocked()
		for _, cancelFn := range []*context.CancelFunc{
			&a.previewCancel,
			&a.assetCancel,
			&a.previewProxyCancel,
			&a.sbCancel,
			&a.ytdlCancel,
			&a.ffdlCancel,
			&a.updateCancel,
		} {
			if *cancelFn != nil {
				(*cancelFn)()
				*cancelFn = nil
			}
		}
		assetsDir := a.assetsDir
		a.mu.Unlock()

		log.Info("Live UI closing")
		if a.streamProxy != nil {
			_ = a.streamProxy.Close(ctx)
		}
		if a.queueMgr != nil {
			a.queueMgr.CancelActive()
		}

		waitCtx := ctx
		var cancel context.CancelFunc
		if waitCtx == nil {
			waitCtx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
		} else if _, hasDeadline := waitCtx.Deadline(); !hasDeadline {
			waitCtx, cancel = context.WithTimeout(waitCtx, 2*time.Second)
		}
		if cancel != nil {
			defer cancel()
		}

		done := make(chan struct{})
		go func() {
			a.workers.Wait()
			if a.queueMgr != nil {
				_ = a.queueMgr.Wait(waitCtx)
			}
			close(done)
		}()
		select {
		case <-done:
		case <-waitCtx.Done():
			log.Warn("Live UI close timed out waiting for workers")
		}

		preview.CleanupAssets(assetsDir, "ytadv_")
		log.Info("Live UI closed")
	})
	return nil
}

func (a *App) InvalidateBinaryCaches() {
	a.mu.Lock()
	a.ytCache = cachedBin{}
	a.ffCache = cachedBin{}
	a.refreshHelpersLocked()
	a.mu.Unlock()
	a.syncQueueAndRender(true)
}

func isTypingEvent(ev pluginapi.UIEvent) bool {
	if ev.Kind != pluginapi.UIEventChange {
		return false
	}
	switch ev.Node {
	case "url_input", "filename_template", "playlist_items", "sub_langs_input", "proxy_url", "rate_limit", "time_start_input", "time_end_input":
		return true
	default:
		return false
	}
}

func (a *App) Event(ctx context.Context, ev pluginapi.UIEvent, session *pluginapi.UISession) error {
	a.mu.Lock()
	a.session = session
	if session != nil && a.assetsDir == "" {
		a.assetsDir = session.AssetsDir()
	}
	if !isTypingEvent(ev) {
		a.refreshHelpersLocked()
	}
	s := &a.state

	switch ev.Node {
	case "settings":
		a.reloadSettingsFromDiskLocked(false)
		a.refreshHelpersLocked()

	case "main_tabs":
		if ev.Kind == pluginapi.UIEventSelect && ev.Value != "" {
			s.ActiveTab = ev.Value
		}

	case "root":
		switch ev.Kind {
		case pluginapi.UIEventResize, pluginapi.UIEventView:
			var w, h int
			if _, err := fmt.Sscanf(ev.Value, "%dx%d", &w, &h); err == nil && w > 0 {
				s.ViewportW, s.ViewportH = w, h
			}
		case pluginapi.UIEventShortcut:
			a.handleShortcutLocked(ev.Value)
		}

	case "main_split":
		if ev.Kind == pluginapi.UIEventResize {
			if ev.Value == "collapsed" {
				s.RailCollapsed = true
			} else if ev.Value == "expanded" {
				s.RailCollapsed = false
			} else if sz, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 32); err == nil && sz > 0 {
				s.RailWidth = float32(sz)
				s.RailCollapsed = false
			}
		}

	case "btn_rail_toggle":
		s.RailCollapsed = !s.RailCollapsed
	case "btn_rail_expand":
		s.RailCollapsed = false
	case "btn_deck_toggle":
		s.DeckCollapsed = !s.DeckCollapsed

	case "url_input":
		s.URL = ev.Value
		s.ErrorMsg = ""
		if ev.Kind == pluginapi.UIEventSubmit {
			a.mu.Unlock()
			a.startPreview()
			return nil
		}
	case "btn_clear_url":
		s.URL = ""
		s.ErrorMsg = ""
		s.PreviewError = ""
		s.PreviewNote = ""
		s.StatusMsg = ""
		s.FullscreenOpen = false
		s.IsPlaying = false
		s.PlayEnded = false
		s.VideoErr = ""
		s.VideoStreamURL = ""
		s.LocalPreviewAsset = ""
		s.EmbedPreviewURL = ""
		s.EmbedRev = 0
		s.EmbedReady = false
		s.EmbedErrCode = 0
		s.EmbedErrMsg = ""
		s.UseWebPreview = false
		s.FallbackReason = ""
		s.FallbackBannerDismissed = false
		if a.streamProxy != nil {
			a.streamProxy.Clear()
		}
	case "btn_preview":
		if ev.Kind == pluginapi.UIEventClick {
			a.mu.Unlock()
			a.startPreview()
			return nil
		}
	case "btn_cancel_preview", "btn_cancel_load":
		if a.previewCancel != nil {
			a.previewCancel()
			a.previewCancel = nil
		}
		if a.assetCancel != nil {
			a.assetCancel()
			a.assetCancel = nil
		}
		s.PreviewLoading = false
		s.StripLoading = false
		s.StatusMsg = "Preview canceled"

	case "need_ytdlp_btn":
		a.startHelperDownloadLocked("ytdlp")
	case "btn_cancel_ytdlp_dl":
		if a.ytdlCancel != nil {
			a.ytdlCancel()
			a.ytdlCancel = nil
		}
		s.YTDLPDownloading = false
		s.StatusMsg = "yt-dlp download canceled"
	case "need_ffmpeg_btn":
		a.startHelperDownloadLocked("ffmpeg")
	case "btn_cancel_ffmpeg_dl":
		if a.ffdlCancel != nil {
			a.ffdlCancel()
			a.ffdlCancel = nil
		}
		s.FFmpegDownloading = false
		s.StatusMsg = "FFmpeg download canceled"

	case "video_player":
		if ev.Kind == pluginapi.UIEventMedia {
			prevPlaying := s.IsPlaying
			prevEnded := s.PlayEnded
			prevErr := s.VideoErr
			a.applyMediaEventLocked(ev.Value)
			if s.IsPlaying == prevPlaying && s.PlayEnded == prevEnded && s.VideoErr == prevErr {
				a.mu.Unlock()
				return nil
			}
		}

	case "btn_play_pause", "fs_play_pause":
		a.togglePlayPauseLocked()
	case "btn_stop", "fs_stop":
		a.stopPlaybackLocked()
	case "btn_skip_back", "fs_skip_back":
		if hasControllableVideo(*s) {
			a.seekRelativeLocked(-5)
		}
	case "btn_skip_fwd", "fs_skip_fwd":
		if hasControllableVideo(*s) {
			a.seekRelativeLocked(+5)
		}
	case "btn_loop_toggle", "fs_loop_toggle":
		if hasControllableVideo(*s) {
			s.LoopSelection = !s.LoopSelection
		}
	case "btn_mute_toggle", "fs_mute_toggle":
		if hasControllableVideo(*s) {
			s.Muted = !s.Muted
			if s.Muted {
				a.sendEmbedCmdLocked("mute", 0)
			} else {
				a.sendEmbedCmdLocked("unmute", 0)
			}
		}
	case "vol_slider", "fs_vol_slider":
		if ev.Kind == pluginapi.UIEventChange && hasControllableVideo(*s) {
			if v, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
				if v < 0 {
					v = 0
				} else if v > 1 {
					v = 1
				}
				s.Volume = v
				if v > 0 && s.Muted {
					s.Muted = false
					a.sendEmbedCmdLocked("unmute", 0)
				}
				a.sendEmbedCmdLocked("volume", v)
			}
		}
	case "btn_dismiss_fallback_banner":
		s.FallbackBannerDismissed = true
	case "btn_reload_web_preview":
		if s.Meta != nil && a.streamProxy != nil {
			vid := engine.ExtractYouTubeVideoID(s.URL)
			if vid == "" && s.Meta.WebpageURL != "" {
				vid = engine.ExtractYouTubeVideoID(s.Meta.WebpageURL)
			}
			if vid != "" {
				if embedURL, err := a.streamProxy.SetEmbedVideoID(vid); err == nil {
					s.EmbedPreviewURL = embedURL
					s.EmbedRev = a.streamProxy.EmbedRev()
					s.EmbedReady = false
					s.EmbedErrCode = 0
					s.EmbedErrMsg = ""
					s.IsPlaying = false
					s.PlayEnded = false
					s.UseWebPreview = true
				}
			}
		}
	case "btn_fullscreen":
		if hasPlayableVideo(*s) {
			s.FullscreenOpen = true
		}
	case "fs_dialog":
		if ev.Kind == pluginapi.UIEventClose {
			s.FullscreenOpen = false
		}
	case "btn_load_preview":
		s.PreviewLoaded = true
		if s.Meta != nil && s.Meta.PlayableURL != "" && s.VideoStreamURL == "" {
			if u, err := a.setStreamProxyFromMetaLocked(s.Meta, s.ProxyURL); err == nil {
				s.VideoStreamURL = u
			}
		}
		if s.VideoStreamURL == "" && s.EmbedPreviewURL != "" {
			s.UseWebPreview = true
			s.FallbackReason = "no_playable_stream"
			s.FallbackBannerDismissed = false
		}
	case "btn_use_web_preview":
		if s.EmbedPreviewURL != "" {
			s.UseWebPreview = true
			s.FallbackReason = ""
			s.FallbackBannerDismissed = false
			s.EmbedErrCode = 0
			s.EmbedErrMsg = ""
			s.PreviewLoaded = true
			s.IsPlaying = false
			s.FullscreenOpen = false
		}
	case "btn_retry_stream":
		s.UseWebPreview = false
		s.FallbackReason = ""
		s.FallbackBannerDismissed = false
		s.EmbedErrCode = 0
		s.EmbedErrMsg = ""
		s.EmbedReady = false
		s.VideoErr = ""
		s.PreviewNote = ""
		s.IsPlaying = false
		s.PlayEnded = false
		if s.Meta != nil && s.Meta.PlayableURL != "" {
			if u, err := a.setStreamProxyFromMetaLocked(s.Meta, s.ProxyURL); err == nil {
				s.VideoStreamURL = u
			}
		}
	case "btn_dl_preview_proxy":
		a.startPreviewProxyDownloadLocked()
	case "btn_cancel_preview_dl":
		if a.previewProxyCancel != nil {
			a.previewProxyCancel()
			a.previewProxyCancel = nil
		}
		s.PreviewProxyLoading = false
		s.PreviewProxyMsg = ""
		s.StatusMsg = "Preview download canceled"

	case "btn_download":
		if ev.Kind == pluginapi.UIEventClick {
			a.mu.Unlock()
			a.enqueueCurrent(true)
			return nil
		}
	case "btn_add_queue":
		if ev.Kind == pluginapi.UIEventClick {
			a.mu.Unlock()
			a.enqueueCurrent(false)
			return nil
		}
	case "btn_start_queue":
		a.mu.Unlock()
		a.startQueue()
		return nil
	case "btn_cancel_queue", "btn_cancel_queue_tab":
		a.mu.Unlock()
		a.queueMgr.CancelActive()
		return nil
	case "btn_retry_failed":
		a.mu.Unlock()
		n := a.queueMgr.RetryFailed()
		if n > 0 {
			a.mu.Lock()
			a.state.StatusMsg = fmt.Sprintf("Re-queued %d failed item(s)", n)
			a.mu.Unlock()
			a.startQueue()
		}
		return nil
	case "btn_clear_done":
		a.mu.Unlock()
		a.queueMgr.ClearCompleted()
		return nil

	// Trim controls
	case "trim_canvas":
		if ev.Kind == pluginapi.UIEventClick && s.Meta != nil && s.Meta.Duration > 0 {
			var xPx, yPx float64
			if _, err := fmt.Sscanf(ev.Value, "%f,%f", &xPx, &yPx); err == nil {
				trackW := ComputeTrackWidth(s.ViewportW)
				t := XToTime(xPx, s.Meta.Duration, trackW)
				a.seekToLocked(t)
			}
		}
	case "trim_start", "trim_end":
		if ev.Kind == pluginapi.UIEventDragEnd && s.Meta != nil && s.Meta.Duration > 0 {
			var xPx float64
			_, _ = fmt.Sscanf(ev.Value, "%f,", &xPx)
			trackW := ComputeTrackWidth(s.ViewportW)
			ns, ne := ApplyHandleDrag(ev.Node, xPx, s.StartSec, s.EndSec, s.Meta.Duration, trackW)
			s.StartSec, s.EndSec = ns, ne
			s.StartText = FormatTimestamp(ns)
			s.EndText = FormatTimestamp(ne)
			if ev.Node == "trim_start" {
				a.seekToLocked(ns)
			} else {
				a.seekToLocked(ne)
			}
		}
	case "trim_window":
		if ev.Kind == pluginapi.UIEventDragEnd && s.Meta != nil && s.Meta.Duration > 0 {
			var xPx float64
			_, _ = fmt.Sscanf(ev.Value, "%f,", &xPx)
			trackW := ComputeTrackWidth(s.ViewportW)
			ns, ne := ApplyWindowDrag(xPx, s.StartSec, s.EndSec, s.Meta.Duration, trackW)
			s.StartSec, s.EndSec = ns, ne
			s.StartText = FormatTimestamp(ns)
			s.EndText = FormatTimestamp(ne)
			a.seekToLocked(ns)
		}
	case "time_start_input":
		s.StartText = ev.Value
		if sec, ok := ParseTimestamp(ev.Value); ok {
			if s.Meta != nil && s.Meta.Duration > 0 && sec > s.Meta.Duration {
				sec = s.Meta.Duration
			}
			if s.EndSec > 0 && sec >= s.EndSec && s.Meta != nil && s.Meta.Duration > 0 {
				sec = maxFloat(0, s.EndSec-1)
			}
			s.StartSec = sec
			a.seekToLocked(sec)
		}
	case "time_end_input":
		s.EndText = ev.Value
		if sec, ok := ParseTimestamp(ev.Value); ok {
			if s.Meta != nil && s.Meta.Duration > 0 && sec > s.Meta.Duration {
				sec = s.Meta.Duration
			}
			if sec <= s.StartSec {
				sec = s.StartSec + 1
				if s.Meta != nil && s.Meta.Duration > 0 && sec > s.Meta.Duration {
					sec = s.Meta.Duration
				}
			}
			s.EndSec = sec
			a.seekToLocked(sec)
		}
	case "btn_mark_in", "fs_mark_in":
		a.markInAtPlayheadLocked()
	case "btn_mark_out", "fs_mark_out":
		a.markOutAtPlayheadLocked()
	case "btn_trim_reset":
		s.StartSec = 0
		s.SelectedChapter = "none"
		if s.Meta != nil && s.Meta.Duration > 0 {
			s.EndSec = s.Meta.Duration
			s.StartText = FormatTimestamp(0)
			s.EndText = FormatTimestamp(s.Meta.Duration)
		} else {
			s.EndSec = 0
			s.StartText = ""
			s.EndText = ""
		}
		a.seekToLocked(0)
	case "chapter_select":
		s.SelectedChapter = ev.Value
		if idx, err := strconv.Atoi(ev.Value); err == nil && s.Meta != nil && idx >= 0 && idx < len(s.Meta.Chapters) {
			ch := s.Meta.Chapters[idx]
			s.StartSec = ch.StartTime
			s.EndSec = ch.EndTime
			if s.EndSec <= s.StartSec && s.Meta.Duration > s.StartSec {
				s.EndSec = s.Meta.Duration
			}
			s.StartText = FormatTimestamp(s.StartSec)
			s.EndText = FormatTimestamp(s.EndSec)
			a.seekToLocked(s.StartSec)
		}
	case "btn_add_clip":
		a.addCurrentClipLocked()
	case "btn_split_chapters":
		a.splitChaptersLocked()
	case "btn_snapshot_hd", "fs_snapshot_hd":
		sec := s.PlayheadSec
		a.mu.Unlock()
		a.saveHDFrameAsync(sec, "frame")
		return nil

	// Stream & Format fields
	case "output_kind":
		a.setOutputKindLocked(ev.Value)
	case "playlist_items":
		s.PlaylistItems = ev.Value
	case "video_stream":
		s.VideoStream = ev.Value
	case "audio_stream":
		s.AudioStream = ev.Value
	case "output_format":
		s.OutputFormat = ev.Value
		s.TranscriptOnly = (ev.Value == "srt" || ev.Value == "vtt" || ev.Value == "txt")
		if s.TranscriptOnly {
			s.OutputKind = "transcript"
			s.SubFormat = ev.Value
		} else if ev.Value == "mp3" || ev.Value == "m4a" || ev.Value == "wav" || ev.Value == "flac" {
			s.OutputKind = "audio"
			s.VideoStream = "none"
		} else {
			s.OutputKind = "video"
			if s.VideoStream == "none" {
				s.VideoStream = "bestvideo[height<=1080]"
			}
		}
	case "audio_quality":
		s.AudioQuality = ev.Value
	case "filename_template":
		s.FilenameTemplate = ev.Value
	case "force_keyframes":
		s.ForceKeyframesCuts = ev.Value == "true"
	case "sponsorblock_mode":
		s.SponsorBlockMode = ev.Value
		if ev.Value == "none" {
			if a.sbCancel != nil {
				a.sbCancel()
				a.sbCancel = nil
			}
			s.SponsorSegs = nil
		} else if s.Meta != nil && len(s.SponsorSegs) == 0 {
			a.triggerSponsorBlockFetchLocked()
		}
	case "embed_subtitles":
		s.EmbedSubtitles = ev.Value == "true"
	case "write_auto_subs":
		s.WriteAutoSubs = ev.Value == "true"
	case "sub_langs_input":
		s.CustomSubLangs = ev.Value
	case "embed_thumbnail":
		s.EmbedThumbnail = ev.Value == "true"
	case "embed_chapters":
		s.EmbedChapters = ev.Value == "true"
	case "embed_metadata":
		s.EmbedMetadata = ev.Value == "true"

	// Network & Auth
	case "cookies_browser":
		s.CookiesBrowser = ev.Value
	case "cookies_file":
		s.CookiesFile = ev.Value
	case "concurrent_fragments":
		if n, err := strconv.Atoi(ev.Value); err == nil && n >= 1 {
			s.ConcurrentFragments = n
		}
	case "proxy_url":
		s.ProxyURL = ev.Value
	case "rate_limit":
		s.RateLimit = ev.Value
	case "parallel_downloads":
		if n, err := strconv.Atoi(ev.Value); err == nil && n >= 1 && n <= 3 {
			s.ParallelDownloads = n
		}
	case "auto_retry":
		s.AutoRetry = ev.Value == "true"
	case "continue_on_error":
		s.ContinueOnError = ev.Value == "true"
	case "output_dir_picker":
		if d := expandHome(ev.Value); d != "" {
			s.OutputDir = d
		}
	case "btn_toggle_subs_sb":
		s.ShowSubsSB = !s.ShowSubsSB
	case "btn_toggle_advanced":
		s.ShowAdvanced = !s.ShowAdvanced
	case "btn_toggle_cmd":
		s.ShowCmdPreview = !s.ShowCmdPreview
	case "preset_select":
		if ev.Value != "" {
			ApplyPreset(s, ev.Value)
			if s.SponsorBlockMode != "none" && s.Meta != nil && len(s.SponsorSegs) == 0 {
				a.triggerSponsorBlockFetchLocked()
			} else if s.SponsorBlockMode == "none" {
				s.SponsorSegs = nil
			}
		}
	case "btn_update_ytdlp":
		a.startUpdateYTDLPLocked()

	default:
		if handled := a.handleDynamicNodeLocked(ev); handled {
			return nil
		}
	}

	tree := RenderTree(a.state)
	a.mu.Unlock()
	a.renderTree(tree, true)
	return nil
}

func (a *App) handleShortcutLocked(key string) {
	s := &a.state
	switch key {
	case "Escape":
		if s.FullscreenOpen {
			s.FullscreenOpen = false
		}
	case "Space", "k":
		a.togglePlayPauseLocked()
	case "j":
		if hasControllableVideo(*s) {
			a.seekRelativeLocked(-5)
		}
	case "l":
		if hasControllableVideo(*s) {
			a.seekRelativeLocked(+5)
		}
	case "Home":
		a.seekToLocked(s.StartSec)
	case "End":
		if s.Meta != nil && s.Meta.Duration > 0 {
			target := s.EndSec
			if target <= 0 {
				target = s.Meta.Duration
			}
			a.seekToLocked(target)
		}
	case "i":
		a.markInAtPlayheadLocked()
	case "o":
		a.markOutAtPlayheadLocked()
	case "m":
		if hasControllableVideo(*s) {
			s.Muted = !s.Muted
			if s.Muted {
				a.sendEmbedCmdLocked("mute", 0)
			} else {
				a.sendEmbedCmdLocked("unmute", 0)
			}
		}
	case "Shift+l":
		if hasControllableVideo(*s) {
			s.LoopSelection = !s.LoopSelection
		}
	case "f":
		if hasPlayableVideo(*s) {
			s.FullscreenOpen = !s.FullscreenOpen
		}
	case "s":
		if s.HasFFmpeg && s.Meta != nil && s.Meta.StreamURL != "" {
			sec := s.PlayheadSec
			a.mu.Unlock()
			a.saveHDFrameAsync(sec, "frame")
			a.mu.Lock()
		}
	}
}

// handleDynamicNodeLocked returns true if it already unlocked a.mu and dispatched async/sync work.
func (a *App) handleDynamicNodeLocked(ev pluginapi.UIEvent) bool {
	s := &a.state
	switch {
	case strings.HasPrefix(ev.Node, "preset_"):
		ApplyPreset(s, strings.TrimPrefix(ev.Node, "preset_"))
		if s.SponsorBlockMode != "none" && s.Meta != nil && len(s.SponsorSegs) == 0 {
			a.triggerSponsorBlockFetchLocked()
		} else if s.SponsorBlockMode == "none" {
			s.SponsorSegs = nil
		}
	case strings.HasPrefix(ev.Node, "sb_cat_"):
		cat := strings.TrimPrefix(ev.Node, "sb_cat_")
		s.SponsorBlockCats[cat] = ev.Value == "true"
		if s.SponsorBlockMode != "none" && s.Meta != nil {
			a.triggerSponsorBlockFetchLocked()
		}
	case strings.HasPrefix(ev.Node, "sub_chip_"):
		idxStr := strings.TrimPrefix(ev.Node, "sub_chip_")
		if idx, err := strconv.Atoi(idxStr); err == nil && s.Meta != nil && idx >= 0 && idx < len(s.Meta.SubtitleLangs) {
			code := s.Meta.SubtitleLangs[idx].Code
			s.SelectedSubLangs[code] = ev.Value == "true"
			s.CustomSubLangs = strings.Join(selectedKeys(s.SelectedSubLangs), ",")
		}
	case strings.HasPrefix(ev.Node, "chapter_"):
		idx, err := strconv.Atoi(strings.TrimPrefix(ev.Node, "chapter_"))
		if err == nil && s.Meta != nil && idx >= 0 && idx < len(s.Meta.Chapters) {
			ch := s.Meta.Chapters[idx]
			s.StartSec = ch.StartTime
			s.EndSec = ch.EndTime
			if s.EndSec <= s.StartSec && s.Meta.Duration > s.StartSec {
				s.EndSec = s.Meta.Duration
			}
			s.StartText = FormatTimestamp(s.StartSec)
			s.EndText = FormatTimestamp(s.EndSec)
			a.seekToLocked(s.StartSec)
		}
	case strings.HasPrefix(ev.Node, "clip_select_"):
		id := strings.TrimPrefix(ev.Node, "clip_select_")
		for _, cl := range s.Clips {
			if cl.ID == id {
				s.StartSec = cl.Start
				s.EndSec = cl.End
				s.StartText = FormatTimestamp(cl.Start)
				s.EndText = FormatTimestamp(cl.End)
				a.seekToLocked(cl.Start)
				break
			}
		}
	case strings.HasPrefix(ev.Node, "clip_remove_"):
		id := strings.TrimPrefix(ev.Node, "clip_remove_")
		filtered := s.Clips[:0]
		for _, cl := range s.Clips {
			if cl.ID != id {
				filtered = append(filtered, cl)
			}
		}
		s.Clips = filtered
	case strings.HasPrefix(ev.Node, "q_remove_"):
		id := strings.TrimPrefix(ev.Node, "q_remove_")
		a.mu.Unlock()
		a.queueMgr.Remove(id)
		return true
	}
	return false
}

func (a *App) applySettingsLocked(settings map[string]string, isOpen bool) {
	if settings == nil {
		settings = map[string]string{}
	}
	a.state.Settings = settings
	diskOutDir := expandHome(settings["download_dir"])
	if diskOutDir == "" {
		diskOutDir = expandHome("~/Downloads")
	}
	if isOpen || a.state.OutputDir == "" || diskOutDir != a.lastDiskOutDir {
		a.state.OutputDir = diskOutDir
	}
	a.lastDiskOutDir = diskOutDir

	if isOpen || settings["quality"] != "" {
		switch settings["quality"] {
		case "best":
			a.state.VideoStream = "bestvideo"
		case "2160":
			a.state.VideoStream = "bestvideo[height<=2160]"
		case "1440":
			a.state.VideoStream = "bestvideo[height<=1440]"
		case "1080":
			a.state.VideoStream = "bestvideo[height<=1080]"
		case "720":
			a.state.VideoStream = "bestvideo[height<=720]"
		case "audio":
			a.state.VideoStream = "none"
			a.state.OutputFormat = "mp3"
		}
	}
	if settings["embed_subtitles"] == "true" {
		a.state.EmbedSubtitles = true
	} else if !isOpen && settings["embed_subtitles"] == "false" {
		a.state.EmbedSubtitles = false
	}
	if v, ok := settings["storyboard_preview"]; ok {
		a.state.StoryboardPreview = v != "false"
	} else if isOpen {
		a.state.StoryboardPreview = true
	}
	if vp := strings.TrimSpace(settings["video_preview"]); vp == "stream" || vp == "embed" || vp == "manual" || vp == "off" {
		a.state.VideoPreviewMode = vp
		switch vp {
		case "off":
			a.state.PreviewLoaded = false
			a.state.UseWebPreview = false
			a.state.IsPlaying = false
			a.state.FullscreenOpen = false
		case "embed":
			if a.state.Meta != nil && a.state.EmbedPreviewURL != "" {
				a.state.UseWebPreview = true
				a.state.FallbackReason = ""
				a.state.FallbackBannerDismissed = false
				a.state.PreviewLoaded = true
				a.state.IsPlaying = false
				a.state.FullscreenOpen = false
			}
		case "stream":
			if a.state.VideoStreamURL != "" || a.state.LocalPreviewAsset != "" {
				a.state.UseWebPreview = false
				a.state.FallbackReason = ""
				a.state.FallbackBannerDismissed = false
			}
		}
	} else if isOpen {
		a.state.VideoPreviewMode = "stream"
	}
}

func (a *App) reloadSettingsFromDiskLocked(force bool) bool {
	merged := make(map[string]string, len(a.state.Settings)+8)
	for k, v := range a.state.Settings {
		merged[k] = v
	}

	changed := false
	if a.settingsFile != "" {
		if info, err := os.Stat(a.settingsFile); err == nil {
			if force || a.settingsModTime.IsZero() || !info.ModTime().Equal(a.settingsModTime) {
				if data, rerr := os.ReadFile(a.settingsFile); rerr == nil {
					var loaded map[string]any
					if json.Unmarshal(data, &loaded) == nil {
						for k, v := range loaded {
							switch tv := v.(type) {
							case string:
								if k == "download_dir" && shouldKeepExpandedDir(merged[k], tv, force) {
									continue
								}
								merged[k] = tv
							case bool:
								merged[k] = strconv.FormatBool(tv)
							}
						}
						a.settingsModTime = info.ModTime()
						changed = true
					}
				}
			}
		}
	}

	if a.appSettingsFile != "" {
		if info, err := os.Stat(a.appSettingsFile); err == nil {
			if force || a.appSettingsModTime.IsZero() || !info.ModTime().Equal(a.appSettingsModTime) {
				if data, rerr := os.ReadFile(a.appSettingsFile); rerr == nil {
					var appLoaded map[string]any
					if json.Unmarshal(data, &appLoaded) == nil {
						if lvl, ok := appLoaded[pluginapi.SettingLogLevel].(string); ok && strings.TrimSpace(lvl) != "" {
							merged[pluginapi.SettingLogLevel] = strings.TrimSpace(lvl)
						}
						if stDir, ok := appLoaded[pluginapi.SettingSharedToolsDir].(string); ok {
							merged[pluginapi.SettingSharedToolsDir] = strings.TrimSpace(stDir)
						}
						a.appSettingsModTime = info.ModTime()
						changed = true
					}
				}
			}
		}
	}

	if !changed {
		return false
	}

	if merged["binary_path"] != a.state.Settings["binary_path"] ||
		merged[pluginapi.SettingSharedToolsDir] != a.state.Settings[pluginapi.SettingSharedToolsDir] {
		a.ytCache = cachedBin{}
	}
	if merged["ffmpeg_path"] != a.state.Settings["ffmpeg_path"] ||
		merged[pluginapi.SettingSharedToolsDir] != a.state.Settings[pluginapi.SettingSharedToolsDir] {
		a.ffCache = cachedBin{}
	}
	if lvl := merged[pluginapi.SettingLogLevel]; lvl != "" && a.session != nil {
		a.session.SetLogLevel(lvl)
	}
	a.applySettingsLocked(merged, force)
	a.loggerLocked().Info("settings reloaded",
		"storyboard_preview", a.state.StoryboardPreview,
		"log_level", merged[pluginapi.SettingLogLevel],
	)
	return true
}

func (a *App) refreshHelpersLocked() {
	now := time.Now()
	st := pluginapi.NewSharedTools(a.state.Settings)
	if a.ytCache.checkedAt.IsZero() || now.Sub(a.ytCache.checkedAt) > binaryCacheTTL {
		if p, ok := st.Resolve(a.state.Settings["binary_path"], pluginapi.SharedToolSpec{
			FileName:     "yt-dlp",
			IsExecutable: true,
			CheckPATH:    true,
		}); ok {
			a.ytCache = cachedBin{path: p, err: nil, checkedAt: now}
		} else {
			p, err := engine.ResolveBinary(a.state.Settings["binary_path"], a.dataDir)
			a.ytCache = cachedBin{path: p, err: err, checkedAt: now}
		}
	}
	if a.ffCache.checkedAt.IsZero() || now.Sub(a.ffCache.checkedAt) > binaryCacheTTL {
		if p, ok := st.Resolve(a.state.Settings["ffmpeg_path"], pluginapi.SharedToolSpec{
			FileName:     "ffmpeg",
			IsExecutable: true,
			CheckPATH:    true,
		}); ok {
			a.ffCache = cachedBin{path: p, err: nil, checkedAt: now}
		} else {
			p, err := engine.ResolveFFmpeg(a.state.Settings["ffmpeg_path"], a.dataDir)
			a.ffCache = cachedBin{path: p, err: err, checkedAt: now}
		}
	}
	a.state.HasYTDLP = a.ytCache.err == nil
	a.state.YTDLPPath = a.ytCache.path
	a.state.HasFFmpeg = a.ffCache.err == nil
	a.state.FFmpegPath = a.ffCache.path
}

func (a *App) startHelperDownloadLocked(which string) {
	if a.closed {
		return
	}
	targetDir := ""
	if a.session != nil {
		targetDir = a.session.SharedToolsDir()
	}
	if targetDir == "" {
		targetDir = filepath.Join(a.dataDir, "bin")
	}
	baseCtx, log := a.workerCtxLocked()

	if which == "ytdlp" {
		if a.state.YTDLPDownloading {
			return
		}
		if a.ytdlCancel != nil {
			a.ytdlCancel()
		}
		dctx, cancel := context.WithCancel(baseCtx)
		a.ytdlCancel = cancel
		a.state.YTDLPDownloading = true
		a.state.YTDLPDownloadPct = 0
		a.state.YTDLPDownloadMsg = "Downloading yt-dlp…"
		a.state.ErrorMsg = ""
		a.workers.Add(1)
		go func() {
			defer a.workers.Done()
			defer cancel()
			log.Info("in-plugin yt-dlp download started", "target_dir", filepath.Base(targetDir))
			var lastEmit time.Time
			dest, err := engine.EnsureYTDLPInDir(dctx, targetDir, func(done, total int64) {
				now := time.Now()
				if !lastEmit.IsZero() && now.Sub(lastEmit) < 150*time.Millisecond {
					return
				}
				lastEmit = now
				pct := 0.0
				if total > 0 {
					pct = float64(done) / float64(total) * 100
				}
				a.mu.Lock()
				if a.state.YTDLPDownloading {
					a.state.YTDLPDownloadPct = pct
					a.state.YTDLPDownloadMsg = fmt.Sprintf("Downloading yt-dlp %.0f%%", pct)
					t := RenderTree(a.state)
					a.mu.Unlock()
					a.renderTree(t, false)
					return
				}
				a.mu.Unlock()
			})
			a.mu.Lock()
			a.state.YTDLPDownloading = false
			if err == nil {
				a.ytCache = cachedBin{}
				a.refreshHelpersLocked()
				a.state.StatusMsg = "Installed yt-dlp (" + filepath.Base(dest) + ")"
				a.state.ErrorMsg = ""
				log.Info("in-plugin yt-dlp download complete")
			} else if dctx.Err() == nil {
				a.state.ErrorMsg = "yt-dlp download failed: " + err.Error()
				log.Error("in-plugin yt-dlp download failed", "err", pluginapi.RedactString(err.Error()))
			}
			t := RenderTree(a.state)
			a.mu.Unlock()
			a.renderTree(t, true)
		}()
		return
	}

	if a.state.FFmpegDownloading {
		return
	}
	if a.ffdlCancel != nil {
		a.ffdlCancel()
	}
	dctx, cancel := context.WithCancel(baseCtx)
	a.ffdlCancel = cancel
	a.state.FFmpegDownloading = true
	a.state.FFmpegDownloadPct = 0
	a.state.FFmpegDownloadMsg = "Downloading ffmpeg…"
	a.state.ErrorMsg = ""
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer cancel()
		log.Info("in-plugin ffmpeg download started", "target_dir", filepath.Base(targetDir))
		var lastEmit time.Time
		dest, err := engine.EnsureFFmpegInDir(dctx, targetDir, func(done, total int64) {
			now := time.Now()
			if !lastEmit.IsZero() && now.Sub(lastEmit) < 150*time.Millisecond {
				return
			}
			lastEmit = now
			pct := 0.0
			if total > 0 {
				pct = float64(done) / float64(total) * 100
			}
			a.mu.Lock()
			if a.state.FFmpegDownloading {
				a.state.FFmpegDownloadPct = pct
				a.state.FFmpegDownloadMsg = fmt.Sprintf("Downloading ffmpeg %.0f%%", pct)
				t := RenderTree(a.state)
				a.mu.Unlock()
				a.renderTree(t, false)
				return
			}
			a.mu.Unlock()
		})
		a.mu.Lock()
		a.state.FFmpegDownloading = false
		if err == nil {
			a.ffCache = cachedBin{}
			a.refreshHelpersLocked()
			a.state.StatusMsg = "Installed ffmpeg (" + filepath.Base(dest) + ")"
			a.state.ErrorMsg = ""
			log.Info("in-plugin ffmpeg download complete")
		} else if dctx.Err() == nil {
			a.state.ErrorMsg = "FFmpeg download failed: " + err.Error()
			log.Error("in-plugin ffmpeg download failed", "err", pluginapi.RedactString(err.Error()))
		}
		t := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(t, true)
	}()
}

func (a *App) startPreview() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	cleanURL, err := engine.ParseURL(a.state.URL)
	if err != nil {
		a.state.ErrorMsg = err.Error()
		tree := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(tree, true)
		return
	}
	if !a.state.HasYTDLP {
		a.state.ErrorMsg = "yt-dlp is required to preview media. Click Download yt-dlp above."
		tree := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(tree, true)
		return
	}

	if a.previewCancel != nil {
		a.previewCancel()
	}
	if a.assetCancel != nil {
		a.assetCancel()
	}
	if a.previewProxyCancel != nil {
		a.previewProxyCancel()
	}
	baseCtx, log := a.workerCtxLocked()
	pctx, cancel := context.WithCancel(baseCtx)
	a.previewCancel = cancel
	a.previewSeq++
	seq := a.previewSeq

	a.state.PreviewLoading = true
	a.state.StripLoading = false
	a.state.PreviewProxyLoading = false
	a.state.LoadingURL = cleanURL
	a.state.PreviewError = ""
	a.state.PreviewNote = ""
	a.state.ErrorMsg = ""
	a.state.VideoErr = ""
	a.state.IsPlaying = false
	a.state.PlayEnded = false
	a.state.FullscreenOpen = false
	a.state.StatusMsg = "Fetching video metadata…"
	ytBin := a.state.YTDLPPath
	assetsDir := a.assetsDir
	storyboardEnabled := a.state.StoryboardPreview
	metaOpts := engine.MetadataOptions{
		CookiesBrowser: a.state.CookiesBrowser,
		CookiesFile:    a.state.CookiesFile,
		ProxyURL:       a.state.ProxyURL,
	}
	sbEnabled := a.state.SponsorBlockMode != "none"
	sbCats := selectedKeys(a.state.SponsorBlockCats)
	tree := RenderTree(a.state)
	a.mu.Unlock()

	a.renderTree(tree, true)

	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer cancel()

		meta, err := a.fetchMetaCached(pctx, ytBin, cleanURL, metaOpts)
		if pctx.Err() != nil {
			return
		}
		if err != nil {
			a.mu.Lock()
			if seq == a.previewSeq {
				a.state.PreviewLoading = false
				a.state.LoadingURL = ""
				a.state.PreviewError = "Preview failed: " + err.Error()
				a.state.StatusMsg = ""
				t := RenderTree(a.state)
				a.mu.Unlock()
				a.renderTree(t, true)
				return
			}
			a.mu.Unlock()
			return
		}

		// Publish metadata immediately and unlock workspace (progressive non-blocking load).
		a.mu.Lock()
		if seq != a.previewSeq || a.closed {
			a.mu.Unlock()
			return
		}
		preview.CleanupAssets(assetsDir, "ytadv_")
		a.sbCache.Clear()
		a.state.PreviewLoading = false
		a.state.LoadingURL = ""
		a.state.Meta = meta
		a.state.ThumbAsset = ""
		a.state.StripAsset = ""
		a.state.LocalPreviewAsset = ""
		a.state.VideoStreamURL = ""
		a.state.EmbedPreviewURL = ""
		a.state.EmbedRev = 0
		a.state.EmbedReady = false
		a.state.EmbedErrCode = 0
		a.state.EmbedErrMsg = ""
		a.state.UseWebPreview = false
		a.state.FallbackReason = ""
		a.state.FallbackBannerDismissed = false
		a.state.VideoErr = ""
		a.state.IsPlaying = false
		a.state.PlayEnded = false
		a.state.PlayheadSec = 0
		a.state.SeekTargetSec = 0
		a.lastEmbedRenderPos = 0
		a.state.SelectedChapter = "none"
		a.state.FullscreenOpen = false
		a.state.PreviewLoaded = (a.state.VideoPreviewMode == "stream" || a.state.VideoPreviewMode == "embed")
		a.state.SponsorSegs = nil
		a.state.StartSec = 0
		a.state.EndSec = meta.Duration
		if meta.Duration > 0 {
			a.state.StartText = FormatTimestamp(0)
			a.state.EndText = FormatTimestamp(meta.Duration)
		} else {
			a.state.StartText = ""
			a.state.EndText = ""
		}
		a.state.Clips = nil
		if a.streamProxy != nil {
			a.streamProxy.Clear()
		}
		if meta.Duration > 0 && !meta.IsPlaylist && a.state.VideoPreviewMode != "off" && a.streamProxy != nil {
			if meta.PlayableURL != "" {
				if localURL, perr := a.setStreamProxyFromMetaLocked(meta, metaOpts.ProxyURL); perr == nil {
					a.state.VideoStreamURL = localURL
				}
			}
			vid := engine.ExtractYouTubeVideoID(cleanURL)
			if vid == "" && meta.WebpageURL != "" {
				vid = engine.ExtractYouTubeVideoID(meta.WebpageURL)
			}
			if vid != "" {
				if embedURL, eerr := a.streamProxy.SetEmbedVideoID(vid); eerr == nil {
					a.state.EmbedPreviewURL = embedURL
					a.state.EmbedRev = a.streamProxy.EmbedRev()
				}
			}
			if a.state.VideoPreviewMode == "embed" && a.state.EmbedPreviewURL != "" {
				a.state.UseWebPreview = true
			} else if a.state.VideoPreviewMode == "stream" && a.state.VideoStreamURL == "" && a.state.EmbedPreviewURL != "" {
				a.state.UseWebPreview = true
				a.state.FallbackReason = "no_playable_stream"
			}
		}
		willBuildStrip := storyboardEnabled && assetsDir != "" && meta.Duration > 0 && meta.Storyboard != nil
		a.state.StripLoading = willBuildStrip
		a.state.StatusMsg = fmt.Sprintf("Loaded %q", meta.Title)

		actx, acancel := context.WithCancel(baseCtx)
		a.assetCancel = acancel
		a.state.AssetRev++
		rev := a.state.AssetRev
		t := RenderTree(a.state)
		a.mu.Unlock()

		a.renderTree(t, true)

		// Fetch thumbnail poster, storyboard filmstrip, and SponsorBlock in parallel in the background.
		a.workers.Add(1)
		go func() {
			defer a.workers.Done()
			defer acancel()

			var bg sync.WaitGroup
			var resMu sync.Mutex
			var thumbAsset, stripAsset, note string
			var sbSegs []preview.SponsorSegment
			bgClient, _ := preview.NewHTTPClient(metaOpts.ProxyURL)

			if assetsDir != "" && meta.Thumbnail != "" {
				bg.Add(1)
				go func() {
					defer bg.Done()
					tName := fmt.Sprintf("ytadv_thumb_%d.jpg", rev)
					if preview.DownloadThumbnailWithHeaders(actx, bgClient, meta.Thumbnail, meta.HTTPHeaders, filepath.Join(assetsDir, tName)) == nil {
						resMu.Lock()
						thumbAsset = tName
						resMu.Unlock()
					}
				}()
			}

			if willBuildStrip && meta.Storyboard != nil {
				bg.Add(1)
				go func() {
					defer bg.Done()
					sName := fmt.Sprintf("ytadv_strip_%d.jpg", rev)
					if a.sbCache.LoadAndBuildFilmstrip(actx, bgClient, meta.Storyboard, meta.Duration, 12, 120, 68, filepath.Join(assetsDir, sName)) == nil {
						resMu.Lock()
						stripAsset = sName
						resMu.Unlock()
					}
				}()
			}

			if sbEnabled {
				if vid := engine.ExtractYouTubeVideoID(cleanURL); vid != "" {
					bg.Add(1)
					go func() {
						defer bg.Done()
						segs, sberr := preview.FetchSponsorBlockSegments(actx, nil, "", vid, sbCats, meta.Duration)
						resMu.Lock()
						if sberr == nil {
							sbSegs = segs
						} else {
							note = "SponsorBlock overlay unavailable right now."
						}
						resMu.Unlock()
					}()
				}
			}

			bg.Wait()
			if actx.Err() != nil {
				return
			}

			a.mu.Lock()
			if seq != a.previewSeq || a.closed {
				a.mu.Unlock()
				return
			}
			a.state.StripLoading = false
			if thumbAsset != "" {
				a.state.ThumbAsset = thumbAsset
			}
			if stripAsset != "" {
				a.state.StripAsset = stripAsset
			}
			if len(sbSegs) > 0 {
				a.state.SponsorSegs = sbSegs
			}
			if note != "" && a.state.PreviewNote == "" {
				a.state.PreviewNote = note
			}
			log.Debug("background preview assets ready",
				"has_thumb", thumbAsset != "",
				"has_strip", stripAsset != "",
				"sb_segments", len(sbSegs),
			)
			nt := RenderTree(a.state)
			a.mu.Unlock()
			a.renderTree(nt, true)
		}()
	}()
}

func (a *App) fetchMetaCached(ctx context.Context, ytBin, cleanURL string, opts engine.MetadataOptions) (*engine.VideoMetadata, error) {
	key := cleanURL + "|" + opts.CookiesBrowser + "|" + opts.CookiesFile + "|" + opts.ProxyURL
	a.mu.Lock()
	if cm, ok := a.metaCache[key]; ok && time.Since(cm.fetchedAt) < metaCacheTTL {
		a.mu.Unlock()
		return cm.meta, nil
	}
	a.mu.Unlock()

	meta, err := engine.FetchMetadataWithOptions(ctx, ytBin, cleanURL, opts)
	if err != nil {
		return nil, err
	}

	a.mu.Lock()
	if len(a.metaCache) >= metaCacheMax {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range a.metaCache {
			if oldestKey == "" || v.fetchedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.fetchedAt
			}
		}
		if oldestKey != "" {
			delete(a.metaCache, oldestKey)
		}
	}
	a.metaCache[key] = cachedMeta{meta: meta, fetchedAt: time.Now()}
	a.mu.Unlock()
	return meta, nil
}

func (a *App) setStreamProxyFromMetaLocked(meta *engine.VideoMetadata, proxyURL string) (string, error) {
	if a.streamProxy == nil || meta == nil || meta.PlayableURL == "" {
		return "", fmt.Errorf("stream proxy unavailable")
	}
	var audioSpec *preview.StreamAudioSpec
	if meta.PlayableAudioURL != "" {
		audioSpec = &preview.StreamAudioSpec{
			URL:       meta.PlayableAudioURL,
			Headers:   meta.PlayableAudioHeaders,
			Width:     meta.PlayableWidth,
			Height:    meta.PlayableHeight,
			Bandwidth: meta.PlayableBandwidth,
		}
	}
	return a.streamProxy.SetSourceWithAudio(meta.PlayableURL, meta.PlayableHeaders, proxyURL, meta.PlayableExt, audioSpec)
}

func (a *App) applyMediaEventLocked(val string) {
	s := &a.state
	for _, part := range strings.Split(val, "|") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch k {
		case "pos":
			if sec, err := strconv.ParseFloat(v, 64); err == nil && sec >= 0 {
				s.PlayheadSec = sec
			}
		case "playing":
			s.IsPlaying = v == "1"
		case "ended":
			s.PlayEnded = v == "1"
		case "err":
			if v != "" {
				s.VideoErr = v
				s.IsPlaying = false
				if s.LocalPreviewAsset == "" && s.EmbedPreviewURL != "" {
					s.UseWebPreview = true
					s.FallbackReason = "stream_error"
					s.FallbackBannerDismissed = false
					s.FullscreenOpen = false
					if s.PreviewNote == "" {
						s.PreviewNote = "Native stream unavailable — switched to YouTube web preview."
					}
				}
			}
		}
	}
}

func (a *App) sendEmbedCmdLocked(action string, val float64) {
	if a.streamProxy != nil && hasWebPreview(a.state) && a.state.EmbedErrCode == 0 {
		a.streamProxy.SendEmbedCommand(preview.EmbedCommand{Action: action, Value: val})
		a.embedGuardUntil = time.Now().Add(600 * time.Millisecond)
	}
}

func (a *App) togglePlayPauseLocked() {
	s := &a.state
	if !hasControllableVideo(*s) {
		return
	}
	if s.IsPlaying {
		s.IsPlaying = false
		s.PlaySeq++
		a.sendEmbedCmdLocked("pause", 0)
		return
	}
	if s.PlayEnded || (s.EndSec > s.StartSec && (s.PlayheadSec < s.StartSec-0.1 || s.PlayheadSec >= s.EndSec-0.1)) {
		s.SeekTargetSec = s.StartSec
		s.PlayheadSec = s.StartSec
		s.SeekSeq++
		a.sendEmbedCmdLocked("seek", s.StartSec)
	}
	s.PlayEnded = false
	s.IsPlaying = true
	s.PlaySeq++
	a.sendEmbedCmdLocked("play", 0)
}

func (a *App) stopPlaybackLocked() {
	s := &a.state
	if !hasControllableVideo(*s) {
		return
	}
	target := s.StartSec
	if target < 0 {
		target = 0
	}
	if s.Meta != nil && s.Meta.Duration > 0 && target > s.Meta.Duration {
		target = s.Meta.Duration
	}
	s.IsPlaying = false
	s.PlayEnded = false
	s.PlayheadSec = target
	s.SeekTargetSec = target
	s.PlaySeq++
	s.SeekSeq++
	a.sendEmbedCmdLocked("stop", target)
}

func formatEmbedErrorMsg(code int) string {
	switch code {
	case 101, 150:
		return fmt.Sprintf("The video owner disabled web embedding (YouTube error %d). Download a 360p preview to play and scrub natively.", code)
	case 100:
		return "This video is private or unavailable for web embedding (YouTube error 100)."
	default:
		return fmt.Sprintf("YouTube web player error (%d). Download a 360p preview to play locally.", code)
	}
}

func (a *App) handleEmbedState(st preview.EmbedPlayerState) {
	a.mu.Lock()
	if a.closed || !hasWebPreview(a.state) || (a.state.EmbedRev > 0 && st.Rev != a.state.EmbedRev) {
		a.mu.Unlock()
		return
	}
	s := &a.state
	force := false

	if st.ErrorCode != 0 && st.ErrorCode != s.EmbedErrCode {
		s.IsPlaying = false
		s.PlayEnded = false
		s.EmbedErrCode = st.ErrorCode
		s.EmbedErrMsg = formatEmbedErrorMsg(st.ErrorCode)
		force = true
		t := RenderTree(*s)
		a.mu.Unlock()
		a.renderTree(t, true)
		return
	}

	if st.Ready && !s.EmbedReady {
		s.EmbedReady = true
		if s.Muted {
			a.sendEmbedCmdLocked("mute", 0)
		} else if s.Volume < 0.99 {
			a.sendEmbedCmdLocked("volume", s.Volume)
		}
	}

	if time.Now().After(a.embedGuardUntil) {
		if st.Playing != s.IsPlaying {
			s.IsPlaying = st.Playing
			force = true
		}
		if st.Ended != s.PlayEnded {
			s.PlayEnded = st.Ended
			force = true
		}
		if st.Muted != s.Muted {
			s.Muted = st.Muted
			force = true
		}
		if st.Pos >= 0 {
			s.PlayheadSec = st.Pos
		}
	}

	if s.IsPlaying && s.Meta != nil && s.EndSec > s.StartSec && s.EndSec < s.Meta.Duration-0.25 && st.Pos >= s.EndSec-0.15 {
		if s.LoopSelection {
			s.PlayheadSec = s.StartSec
			a.sendEmbedCmdLocked("seek", s.StartSec)
			force = true
		} else {
			s.IsPlaying = false
			s.PlayEnded = true
			s.PlayheadSec = s.EndSec
			a.sendEmbedCmdLocked("pause", 0)
			force = true
		}
	}

	if !force && math.Abs(s.PlayheadSec-a.lastEmbedRenderPos) < 0.25 {
		a.mu.Unlock()
		return
	}
	a.lastEmbedRenderPos = s.PlayheadSec
	t := RenderTree(*s)
	a.mu.Unlock()
	a.renderTree(t, force)
}

func (a *App) seekToLocked(sec float64) {
	s := &a.state
	if s.Meta == nil || s.Meta.Duration <= 0 {
		return
	}
	if sec < 0 {
		sec = 0
	}
	if sec > s.Meta.Duration {
		sec = s.Meta.Duration
	}
	s.PlayheadSec = sec
	s.SeekTargetSec = sec
	s.PlayEnded = false
	s.SeekSeq++
	a.sendEmbedCmdLocked("seek", sec)
}

func (a *App) seekRelativeLocked(delta float64) {
	s := &a.state
	if s.Meta == nil || s.Meta.Duration <= 0 {
		return
	}
	target := s.PlayheadSec + delta
	minBound := 0.0
	maxBound := s.Meta.Duration
	if s.EndSec > s.StartSec {
		minBound = s.StartSec
		maxBound = s.EndSec
	}
	if target < minBound {
		target = minBound
	}
	if target > maxBound {
		target = maxBound
	}
	a.seekToLocked(target)
}

func (a *App) markInAtPlayheadLocked() {
	s := &a.state
	if s.Meta == nil || s.Meta.Duration <= 0 {
		return
	}
	minClip := math.Min(MinClipSeconds, s.Meta.Duration)
	inSec := s.PlayheadSec
	if inSec < 0 {
		inSec = 0
	}
	if s.EndSec > 0 && inSec > s.EndSec-minClip {
		inSec = maxFloat(0, s.EndSec-minClip)
	}
	s.StartSec = inSec
	s.StartText = FormatTimestamp(inSec)
}

func (a *App) markOutAtPlayheadLocked() {
	s := &a.state
	if s.Meta == nil || s.Meta.Duration <= 0 {
		return
	}
	minClip := math.Min(MinClipSeconds, s.Meta.Duration)
	outSec := s.PlayheadSec
	if outSec > s.Meta.Duration {
		outSec = s.Meta.Duration
	}
	if outSec < s.StartSec+minClip {
		outSec = minFloat(s.Meta.Duration, s.StartSec+minClip)
	}
	s.EndSec = outSec
	s.EndText = FormatTimestamp(outSec)
}

func (a *App) setOutputKindLocked(kind string) {
	s := &a.state
	switch kind {
	case "audio":
		s.OutputKind = "audio"
		s.TranscriptOnly = false
		s.VideoStream = "none"
		if s.OutputFormat != "mp3" && s.OutputFormat != "m4a" && s.OutputFormat != "wav" && s.OutputFormat != "flac" {
			s.OutputFormat = "mp3"
		}
	case "transcript":
		s.OutputKind = "transcript"
		s.TranscriptOnly = true
		if s.OutputFormat != "txt" && s.OutputFormat != "srt" && s.OutputFormat != "vtt" {
			s.OutputFormat = "txt"
		}
		s.SubFormat = s.OutputFormat
	default:
		s.OutputKind = "video"
		s.TranscriptOnly = false
		if s.VideoStream == "none" || s.VideoStream == "" {
			s.VideoStream = "bestvideo[height<=1080]"
		}
		if s.OutputFormat != "mp4" && s.OutputFormat != "mkv" && s.OutputFormat != "webm" && s.OutputFormat != "gif" {
			s.OutputFormat = "mp4"
		}
	}
}

func (a *App) startPreviewProxyDownloadLocked() {
	s := &a.state
	if a.closed || s.PreviewProxyLoading || !s.HasYTDLP || s.Meta == nil || a.assetsDir == "" {
		return
	}
	cleanURL, err := engine.ParseURL(s.URL)
	if err != nil {
		s.ErrorMsg = err.Error()
		return
	}
	if a.previewProxyCancel != nil {
		a.previewProxyCancel()
	}
	baseCtx, log := a.workerCtxLocked()
	pctx, cancel := context.WithCancel(baseCtx)
	a.previewProxyCancel = cancel
	pseq := a.previewSeq

	s.AssetRev++
	rev := s.AssetRev
	outName := fmt.Sprintf("ytadv_preview_%d.mp4", rev)
	outPath := filepath.Join(a.assetsDir, outName)
	ytBin := s.YTDLPPath
	ffBin := s.FFmpegPath
	metaOpts := engine.MetadataOptions{
		CookiesBrowser: s.CookiesBrowser,
		CookiesFile:    s.CookiesFile,
		ProxyURL:       s.ProxyURL,
	}

	s.PreviewProxyLoading = true
	s.PreviewProxyPct = 0
	s.PreviewProxyMsg = "Downloading 360p preview…"
	s.VideoErr = ""
	s.ErrorMsg = ""

	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer cancel()
		log.Info("360p local preview download started")
		var lastEmit time.Time
		err := preview.DownloadPreviewProxy(pctx, ytBin, ffBin, cleanURL, outPath, metaOpts, func(pct float64, detail string) {
			now := time.Now()
			if !lastEmit.IsZero() && now.Sub(lastEmit) < 150*time.Millisecond {
				return
			}
			lastEmit = now
			a.mu.Lock()
			if a.state.PreviewProxyLoading && pseq == a.previewSeq {
				a.state.PreviewProxyPct = pct
				a.state.PreviewProxyMsg = fmt.Sprintf("Downloading 360p preview %.0f%%", pct)
				t := RenderTree(a.state)
				a.mu.Unlock()
				a.renderTree(t, false)
				return
			}
			a.mu.Unlock()
		})

		a.mu.Lock()
		if pseq != a.previewSeq || a.closed {
			a.mu.Unlock()
			_ = os.Remove(outPath)
			return
		}
		a.state.PreviewProxyLoading = false
		if err == nil {
			a.state.LocalPreviewAsset = outName
			a.state.UseWebPreview = false
			a.state.PreviewLoaded = true
			a.state.VideoErr = ""
			a.state.StatusMsg = "360p preview ready"
			log.Info("360p local preview download complete")
		} else if pctx.Err() == nil {
			a.state.ErrorMsg = err.Error()
			log.Error("360p local preview download failed", "err", pluginapi.RedactString(err.Error()))
		}
		t := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(t, true)
	}()
}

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
			a.state.ErrorMsg = "HD Snapshot failed: " + err.Error()
			a.state.StatusMsg = ""
		} else {
			a.state.ErrorMsg = ""
			a.state.StatusMsg = "Saved HD snapshot: " + filepath.Base(outPath)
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
				if cerr := engine.CleanTranscript(src, dst); cerr == nil {
					txtOuts = append(txtOuts, dst)
				}
			}
			if len(txtOuts) > 0 {
				res.Outputs = txtOuts
				res.Summary = fmt.Sprintf("Saved %d transcript(s)", len(txtOuts))
			}
		}
		return res, nil
	})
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

func expandHome(p string) string {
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

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
