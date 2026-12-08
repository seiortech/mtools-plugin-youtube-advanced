package liveui

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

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
			if ev.Value == "history" {
				s.History = a.loadHistoryLocked()
			}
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
			} else if sz, err := strconv.ParseFloat(strings.TrimSpace(ev.Value), 32); err == nil && !math.IsNaN(sz) && !math.IsInf(sz, 0) && sz > 0 {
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
				sec = max(0.0, s.EndSec-1)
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
		if d := ExpandHome(ev.Value); d != "" {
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

	case "btn_detect_ytdlp", "btn_detect_ytdlp_settings":
		a.startBinaryDetectLocked(ctx, "yt-dlp")
	case "btn_detect_ffmpeg", "btn_detect_ffmpeg_settings":
		a.startBinaryDetectLocked(ctx, "ffmpeg")
	case "detect_binary_select":
		if ev.Kind == pluginapi.UIEventSelect {
			if idx, err := strconv.Atoi(strings.TrimSpace(ev.Value)); err == nil && idx >= 0 && idx < len(s.DetectCandidates) {
				s.DetectSelectedIdx = idx
			}
		}
	case "btn_detect_apply":
		if s.DetectModalOpen && len(s.DetectCandidates) > 0 {
			idx := s.DetectSelectedIdx
			if idx < 0 || idx >= len(s.DetectCandidates) {
				idx = 0
			}
			chosen := s.DetectCandidates[idx]
			target := s.DetectModalTarget
			if target == "" {
				target = "yt-dlp"
			}
			s.DetectModalOpen = false
			s.DetectModalTarget = ""
			s.DetectCandidates = nil
			s.DetectSelectedIdx = 0
			a.applyDetectedBinaryLocked(target, chosen)
		}
	case "btn_detect_cancel", "detect_binary_dialog":
		if ev.Node == "btn_detect_cancel" || ev.Kind == pluginapi.UIEventClose {
			s.DetectModalOpen = false
			s.DetectModalTarget = ""
			s.DetectCandidates = nil
			s.DetectSelectedIdx = 0
		}

	case "hist_clear":
		if a.history != nil {
			if err := a.history.ClearAll(); err != nil {
				a.loggerLocked().Warn("failed to clear history", "err", pluginapi.RedactString(err.Error()))
			}
			s.History = a.loadHistoryLocked()
			s.StatusMsg = "History cleared"
		}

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
		if s.DetectModalOpen {
			s.DetectModalOpen = false
			s.DetectModalTarget = ""
			s.DetectCandidates = nil
			s.DetectSelectedIdx = 0
		} else if s.FullscreenOpen {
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
	case strings.HasPrefix(ev.Node, "hist_del_"):
		safeID := strings.TrimPrefix(ev.Node, "hist_del_")
		if a.history != nil {
			if entryID := resolveHistoryEntryID(s.History, safeID); entryID != "" {
				if err := a.history.Delete(entryID); err != nil {
					a.loggerLocked().Warn("failed to delete history item", "err", pluginapi.RedactString(err.Error()))
				}
				s.History = a.loadHistoryLocked()
				s.StatusMsg = "History item removed"
			}
		}
	}
	return false
}
