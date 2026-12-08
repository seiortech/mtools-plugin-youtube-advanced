package liveui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/pluginapi"
	"github.com/seiortech/mtools-sdk/settings"
)

func (a *App) applySettingsLocked(settings map[string]string, isOpen bool) {
	if settings == nil {
		settings = map[string]string{}
	}
	a.state.Settings = settings
	diskOutDir := ExpandHome(settings["download_dir"])
	if diskOutDir == "" {
		diskOutDir = ExpandHome("~/Downloads")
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
				if data, rerr := os.ReadFile(a.settingsFile); rerr != nil {
					a.loggerLocked().Debug("failed to read settings.json", "err", pluginapi.RedactString(rerr.Error()))
				} else {
					var loaded map[string]any
					if uerr := json.Unmarshal(data, &loaded); uerr != nil {
						a.loggerLocked().Warn("failed to parse settings.json", "err", pluginapi.RedactString(uerr.Error()))
					} else {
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
				if data, rerr := os.ReadFile(a.appSettingsFile); rerr != nil {
					a.loggerLocked().Debug("failed to read app_settings_file", "err", pluginapi.RedactString(rerr.Error()))
				} else {
					var appLoaded map[string]any
					if uerr := json.Unmarshal(data, &appLoaded); uerr != nil {
						a.loggerLocked().Warn("failed to parse app_settings_file", "err", pluginapi.RedactString(uerr.Error()))
					} else {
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
	sharedDir := ""
	if a.session != nil {
		sharedDir = a.session.SharedToolsDir()
	}
	if sharedDir == "" {
		sharedDir = a.state.Settings[pluginapi.SettingSharedToolsDir]
	}
	if a.ytCache.checkedAt.IsZero() || now.Sub(a.ytCache.checkedAt) > binaryCacheTTL {
		if p, ok := st.Resolve(a.state.Settings["binary_path"], pluginapi.SharedToolSpec{
			FileName:      "yt-dlp",
			IsExecutable:  true,
			CheckPATH:     true,
			CheckSiblings: true,
		}); ok {
			a.ytCache = cachedBin{path: p, err: nil, checkedAt: now}
		} else if p, err := engine.ResolveBinary(a.state.Settings["binary_path"], a.dataDir); err == nil {
			a.ytCache = cachedBin{path: p, err: nil, checkedAt: now}
		} else if cands := engine.DiscoverYTDLPWith(context.Background(), a.discoverer, a.state.Settings["binary_path"], sharedDir, a.dataDir, false); len(cands) > 0 {
			a.ytCache = cachedBin{path: cands[0].Path, err: nil, checkedAt: now}
		} else {
			a.ytCache = cachedBin{path: "", err: err, checkedAt: now}
		}
	}
	if a.ffCache.checkedAt.IsZero() || now.Sub(a.ffCache.checkedAt) > binaryCacheTTL {
		if p, ok := st.Resolve(a.state.Settings["ffmpeg_path"], pluginapi.SharedToolSpec{
			FileName:      "ffmpeg",
			IsExecutable:  true,
			CheckPATH:     true,
			CheckSiblings: true,
		}); ok {
			a.ffCache = cachedBin{path: p, err: nil, checkedAt: now}
		} else if p, err := engine.ResolveFFmpeg(a.state.Settings["ffmpeg_path"], a.dataDir); err == nil {
			a.ffCache = cachedBin{path: p, err: nil, checkedAt: now}
		} else if cands := engine.DiscoverFFmpegWith(context.Background(), a.discoverer, a.state.Settings["ffmpeg_path"], sharedDir, a.dataDir, false); len(cands) > 0 {
			a.ffCache = cachedBin{path: cands[0].Path, err: nil, checkedAt: now}
		} else {
			a.ffCache = cachedBin{path: "", err: err, checkedAt: now}
		}
	}
	a.state.HasYTDLP = a.ytCache.err == nil
	a.state.YTDLPPath = a.ytCache.path
	a.state.HasFFmpeg = a.ffCache.err == nil
	a.state.FFmpegPath = a.ffCache.path
}

func (a *App) startBinaryDetectLocked(parentCtx context.Context, target string) {
	if a.closed || a.state.DetectingTarget != "" {
		return
	}
	if a.detectCancel != nil {
		a.detectCancel()
	}
	timeout := a.detectTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dctx, cancel := context.WithTimeout(parentCtx, timeout)
	a.detectCancel = cancel
	a.state.DetectingTarget = target
	a.state.ErrorMsg = ""
	a.state.StatusMsg = ""

	cfgKey := "binary_path"
	if target == "ffmpeg" {
		cfgKey = "ffmpeg_path"
	}
	cfgPath := a.state.Settings[cfgKey]
	sharedDir := a.state.Settings[pluginapi.SettingSharedToolsDir]
	if a.session != nil && a.session.SharedToolsDir() != "" {
		sharedDir = a.session.SharedToolsDir()
	}
	dataDir := a.dataDir
	disc := a.discoverer
	log := a.loggerLocked()

	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		defer cancel()

		var cands []bindiscover.Candidate
		if target == "ffmpeg" {
			cands = engine.DiscoverFFmpegWith(dctx, disc, cfgPath, sharedDir, dataDir, true)
		} else {
			cands = engine.DiscoverYTDLPWith(dctx, disc, cfgPath, sharedDir, dataDir, true)
		}

		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return
		}
		a.state.DetectingTarget = ""
		switch len(cands) {
		case 0:
			if errors.Is(dctx.Err(), context.DeadlineExceeded) {
				a.state.ErrorMsg = fmt.Sprintf("Auto-detect %s timed out. Try downloading or setting a custom path in Tool Settings.", target)
			} else {
				a.state.ErrorMsg = fmt.Sprintf("No %s installation found. Click Download to install automatically, or set a custom path in Tool Settings.", target)
			}
			a.state.DetectModalTarget = ""
			a.state.DetectModalOpen = false
			a.state.DetectCandidates = nil
			a.state.DetectSelectedIdx = 0
		case 1:
			a.applyDetectedBinaryLocked(target, cands[0])
		default:
			a.state.DetectModalTarget = target
			a.state.DetectCandidates = cands
			a.state.DetectSelectedIdx = 0
			a.state.DetectModalOpen = true
		}
		tree := RenderTree(a.state)
		a.mu.Unlock()
		log.Info("binary auto-detect complete", "target", target, "candidates", len(cands))
		a.renderTree(tree, true)
	}()
}

func (a *App) applyDetectedBinaryLocked(target string, cand bindiscover.Candidate) {
	chosenPath := filepath.Clean(strings.TrimSpace(cand.Path))
	if chosenPath == "" {
		return
	}
	if a.state.Settings == nil {
		a.state.Settings = make(map[string]string)
	}
	settingKey := "binary_path"
	if target == "ffmpeg" {
		settingKey = "ffmpeg_path"
		a.state.FFmpegVersion = cand.Version
		a.ffCache = cachedBin{}
	} else {
		a.state.YTDLPVersion = cand.Version
		a.ytCache = cachedBin{}
	}
	a.state.Settings[settingKey] = chosenPath

	var saveWarn string
	if a.settingsFile != "" {
		if err := os.MkdirAll(filepath.Dir(a.settingsFile), 0o700); err != nil {
			saveWarn = "Applied for this session, but saving settings.json failed."
			a.loggerLocked().Warn("failed to create settings dir", "err", pluginapi.RedactString(err.Error()))
		} else if store, err := settings.NewJSONSettingsStore(a.settingsFile, nil); err != nil {
			saveWarn = "Applied for this session, but saving settings.json failed."
			a.loggerLocked().Warn("failed to open settings store", "err", pluginapi.RedactString(err.Error()))
		} else {
			store.Set(settingKey, chosenPath)
			if err := store.Save(); err != nil {
				saveWarn = "Applied for this session, but saving settings.json failed."
				a.loggerLocked().Warn("failed to save settings.json", "err", pluginapi.RedactString(err.Error()))
			} else if info, serr := os.Stat(a.settingsFile); serr == nil {
				a.settingsModTime = info.ModTime()
			}
		}
	}

	a.refreshHelpersLocked()
	if saveWarn != "" {
		a.state.ErrorMsg = saveWarn
	} else {
		a.state.ErrorMsg = ""
		label := target
		if cand.Version != "" {
			label = fmt.Sprintf("%s %s", target, cand.Version)
		}
		a.state.StatusMsg = fmt.Sprintf("Selected %s (%s)", label, cand.Source.Label())
	}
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
