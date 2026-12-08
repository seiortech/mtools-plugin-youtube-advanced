package liveui

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/preview"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/queue"
	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/job"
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
	YTDLPVersion      string
	FFmpegVersion     string
	DetectingTarget   string
	DetectModalOpen   bool
	DetectModalTarget string
	DetectCandidates  []bindiscover.Candidate
	DetectSelectedIdx int
	OutputDir         string
	LastSnapshotPath  string
	History           []job.HistoryEntry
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
	detectCancel       context.CancelFunc
	lastRender         time.Time
	embedGuardUntil    time.Time
	lastEmbedRenderPos float64

	sbCache       *preview.StoryboardCache
	streamProxy   *preview.StreamProxy
	queueMgr      *queue.Manager
	metaCache     map[string]cachedMeta
	ytCache       cachedBin
	ffCache       cachedBin
	history       job.HistoryRepository[job.HistoryEntry]
	historyPath   string
	historySeq    uint64
	discoverer    bindiscover.Discoverer
	detectTimeout time.Duration
}

func NewApp(dataDir string) *App {
	a := &App{
		dataDir:       dataDir,
		detectTimeout: 10 * time.Second,
		sbCache:       preview.NewStoryboardCache(),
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
	a.initHistoryForDirLocked(dataDir)
	return a
}

// SetHistoryRepository overrides the history repository (intended for tests).
func (a *App) SetHistoryRepository(repo job.HistoryRepository[job.HistoryEntry]) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.history = repo
	a.historyPath = ""
}

// SetDiscoverer overrides binary discovery (intended for tests).
func (a *App) SetDiscoverer(d bindiscover.Discoverer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.discoverer = d
}

// SetDetectTimeout overrides the binary detection timeout (intended for tests).
func (a *App) SetDetectTimeout(d time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.detectTimeout = d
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
	if dd := strings.TrimSpace(params.Settings[pluginapi.SettingPluginDataDir]); dd != "" {
		a.dataDir = filepath.Clean(dd)
	}
	if sf := strings.TrimSpace(params.Settings["settings_file"]); sf != "" {
		a.settingsFile = sf
	} else if a.dataDir != "" {
		a.settingsFile = filepath.Join(a.dataDir, "settings.json")
	}
	if asf := strings.TrimSpace(params.Settings["app_settings_file"]); asf != "" {
		a.appSettingsFile = asf
	}
	if lvl := strings.TrimSpace(params.Settings[pluginapi.SettingLogLevel]); lvl != "" && session != nil {
		session.SetLogLevel(lvl)
	}
	a.initHistoryForDirLocked(a.dataDir)
	a.applySettingsLocked(params.Settings, true)
	a.reloadSettingsFromDiskLocked(true)
	a.refreshHelpersLocked()
	a.state.History = a.loadHistoryLocked()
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
			&a.detectCancel,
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
