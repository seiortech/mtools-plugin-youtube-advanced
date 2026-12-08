package liveui

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/preview"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func (a *App) startPreview() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	cleanURL, err := engine.ParseURL(a.state.URL)
	if err != nil {
		a.loggerLocked().Warn("preview rejected invalid URL", "err", pluginapi.RedactString(err.Error()))
		a.state.ErrorMsg = err.Error()
		tree := RenderTree(a.state)
		a.mu.Unlock()
		a.renderTree(tree, true)
		return
	}
	a.loggerLocked().Info("starting preview", "url", pluginapi.RedactURL(cleanURL))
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
				} else {
					a.loggerLocked().Warn("stream proxy setup failed", "err", pluginapi.RedactString(perr.Error()))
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
				} else {
					a.loggerLocked().Warn("embed preview setup failed", "err", pluginapi.RedactString(eerr.Error()))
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
			if sec, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(sec) && !math.IsInf(sec, 0) && sec >= 0 {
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
				a.loggerLocked().Warn("native video playback error", "err", pluginapi.RedactString(v))
				if s.LocalPreviewAsset == "" && s.EmbedPreviewURL != "" {
					s.UseWebPreview = true
					s.FallbackReason = "stream_error"
					s.FallbackBannerDismissed = false
					s.FullscreenOpen = false
					if s.PreviewNote == "" {
						s.PreviewNote = "Native stream unavailable — switched to YouTube web preview."
					}
					a.loggerLocked().Info("switched to web embed fallback", "reason", s.FallbackReason)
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
		a.loggerLocked().Warn("youtube embed player error", "code", st.ErrorCode)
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
		inSec = max(0.0, s.EndSec-minClip)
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
		outSec = min(s.Meta.Duration, s.StartSec+minClip)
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
