package liveui

import (
	"fmt"
	"strings"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/queue"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

// RenderTree builds the simplified Studio Bauhaus × Sage Garden Live UITree for the current State.
func RenderTree(s State) pluginapi.UITree {
	rootChildren := make([]pluginapi.UINode, 0, 6)

	// 1. Top Studio Bar
	rootChildren = append(rootChildren, renderTopBar(s))

	// 2. Helper Need Banners (async in-plugin downloads with inline progress & Cancel)
	if !s.HasYTDLP || s.YTDLPDownloading {
		rootChildren = append(rootChildren, renderNeedBanner(
			"need_ytdlp",
			"yt-dlp engine is not installed yet.",
			"Download yt-dlp",
			s.YTDLPDownloading,
			s.YTDLPDownloadPct,
			s.YTDLPDownloadMsg,
			"btn_cancel_ytdlp_dl",
		))
	} else if !s.HasFFmpeg || s.FFmpegDownloading {
		rootChildren = append(rootChildren, renderNeedBanner(
			"need_ffmpeg",
			"FFmpeg not found — needed for merging HD streams, clipping, GIFs, and HD snapshots.",
			"Download FFmpeg",
			s.FFmpegDownloading,
			s.FFmpegDownloadPct,
			s.FFmpegDownloadMsg,
			"btn_cancel_ffmpeg_dl",
		))
	}

	if s.RailCollapsed {
		if s.ErrorMsg != "" {
			rootChildren = append(rootChildren, statusBox("err_banner", "danger", formatErrorBannerMsg(s.ErrorMsg)))
		} else if s.PreviewError != "" {
			rootChildren = append(rootChildren, statusBox("prev_err_banner", "danger", formatErrorBannerMsg(s.PreviewError)))
		} else if s.PreviewNote != "" {
			rootChildren = append(rootChildren, statusBox("trim_partial_note", "warning", s.PreviewNote))
		} else if s.StatusMsg != "" {
			rootChildren = append(rootChildren, statusBox("status_banner", "accent", s.StatusMsg))
		}
	}

	// 3. Resizable / Collapsible Workbench Split (Monitor Stage + Inspector Sidebar)
	splitW := s.RailWidth
	if splitW <= 0 {
		splitW = 320
	}
	if s.RailCollapsed {
		splitW = 48
	} else if s.ViewportW >= 680 {
		maxAllowed := float32(s.ViewportW) * 0.40
		if maxAllowed >= 260 && splitW > maxAllowed {
			splitW = maxAllowed
		}
	}

	rootChildren = append(rootChildren, pluginapi.UINode{
		ID:   "main_split",
		Kind: pluginapi.UINodeSplit,
		Props: mustProps(pluginapi.UISplitProps{
			Axis:               "h",
			Size:               splitW,
			Min:                260,
			Max:                420,
			DefaultSize:        320,
			Collapsible:        true,
			Collapsed:          s.RailCollapsed,
			ResetOnDoubleClick: true,
		}),
		Children: []pluginapi.UINode{
			renderMonitorStage(s),
			renderInspectorSidebar(s),
		},
	})

	// 4. Bottom Collapsible Transport & Trim Deck (only when video duration > 0)
	if shouldShowBottomDeck(s) {
		rootChildren = append(rootChildren, renderTimelineDeck(s))
	}

	// 5. Overlays (workspace-scoped blocking load modal or fullscreen video monitor)
	if s.PreviewLoading {
		rootChildren = append(rootChildren, renderLoadingModal(s))
	} else if s.FullscreenOpen && hasPlayableVideo(s) {
		rootChildren = append(rootChildren, renderFullscreenDialog(s))
	}

	return pluginapi.UITree{
		Root: pluginapi.UINode{
			ID:   "root",
			Kind: pluginapi.UINodeColumn,
			Props: mustProps(pluginapi.UIContainerProps{
				Surface:   "ground",
				Gap:       0,
				Fill:      true,
				Shortcuts: []string{"Space", "k", "j", "l", "i", "o", "Home", "End", "m", "Shift+l", "s", "f", "Escape"},
			}),
			Children: rootChildren,
		},
	}
}

func shouldShowBottomDeck(s State) bool {
	return s.Meta != nil && s.Meta.Duration > 0
}

func canExportCurrent(s State) bool {
	return s.HasYTDLP && strings.TrimSpace(s.URL) != ""
}

func hasWebPreview(s State) bool {
	if s.Meta == nil || s.Meta.Duration <= 0 || s.Meta.IsPlaylist {
		return false
	}
	if s.VideoPreviewMode == "off" || !s.PreviewLoaded || s.PreviewProxyLoading {
		return false
	}
	return s.UseWebPreview && s.LocalPreviewAsset == "" && s.EmbedPreviewURL != ""
}

func hasPlayableVideo(s State) bool {
	if hasWebPreview(s) {
		return false
	}
	if s.Meta == nil || s.Meta.Duration <= 0 {
		return false
	}
	if s.VideoPreviewMode == "off" || !s.PreviewLoaded || s.PreviewProxyLoading {
		return false
	}
	return s.LocalPreviewAsset != "" || (s.VideoStreamURL != "" && s.VideoErr == "")
}

func hasControllableVideo(s State) bool {
	return hasPlayableVideo(s) || (hasWebPreview(s) && s.EmbedErrCode == 0)
}

func clampVolume(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func effectiveVolume(s State) float64 {
	if s.Muted {
		return 0
	}
	return clampVolume(s.Volume)
}

func renderTopBar(s State) pluginapi.UINode {
	urlKids := []pluginapi.UINode{
		{
			ID:   "url_input",
			Kind: pluginapi.UINodeTextInput,
			Props: mustProps(pluginapi.UITextInputProps{
				Value:       s.URL,
				Placeholder: "Paste video or playlist URL (YouTube, Vimeo, TikTok, Twitch...)",
				Grow:        true,
			}),
		},
	}
	if strings.TrimSpace(s.URL) != "" {
		urlKids = append(urlKids, pluginapi.UINode{
			ID:   "btn_clear_url",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    "Clear URL",
				Icon:     "close",
				IconOnly: true,
				Variant:  "ghost",
				Width:    32,
				Height:   32,
				Tooltip:  "Clear URL",
			}),
		})
	}

	var loadBtn pluginapi.UINode
	if s.PreviewLoading {
		loadBtn = pluginapi.UINode{
			ID:   "btn_cancel_preview",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Cancel",
				Variant: "danger",
				Height:  32,
			}),
		}
	} else {
		loadBtn = pluginapi.UINode{
			ID:   "btn_preview",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    "Load",
				Variant:  "secondary",
				Height:   32,
				Disabled: strings.TrimSpace(s.URL) == "" || !s.HasYTDLP,
			}),
		}
	}
	urlKids = append(urlKids, loadBtn)

	leftGroup := pluginapi.UINode{
		ID:   "topbar_left",
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Gap:   8,
			Align: "center",
			Grow:  true,
		}),
		Children: urlKids,
	}

	var rightKids []pluginapi.UINode
	if s.Meta != nil && s.Meta.Title != "" {
		metaTip := formatMetaSummaryTooltip(s.Meta)
		rightKids = append(rightKids, pluginapi.UINode{
			ID:   "summary_title",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:       pluginapi.TruncateUTF8(s.Meta.Title, 32),
				FontSize:   13,
				FontWeight: 600,
				SingleLine: true,
				Tooltip:    metaTip,
			}),
		})
	}

	if s.RailCollapsed {
		if s.QueueRunning {
			rightKids = append(rightKids, pluginapi.UINode{
				ID:   "btn_cancel_queue",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label:   "Cancel",
					Variant: "danger",
					Icon:    "close",
					Height:  32,
				}),
			})
		} else {
			rightKids = append(rightKids, pluginapi.UINode{
				ID:   "btn_download",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label:    "Export",
					Variant:  "primary",
					Height:   32,
					Disabled: !canExportCurrent(s),
				}),
			})
		}
	}

	toggleIcon := "collapse-right"
	toggleTip := "Collapse Inspector"
	if s.RailCollapsed {
		toggleIcon = "collapse-left"
		toggleTip = "Expand Inspector"
	}
	rightKids = append(rightKids, pluginapi.UINode{
		ID:   "btn_rail_toggle",
		Kind: pluginapi.UINodeButton,
		Props: mustProps(pluginapi.UIButtonProps{
			Label:    toggleTip,
			Icon:     toggleIcon,
			IconOnly: true,
			Variant:  "secondary",
			Width:    32,
			Height:   32,
			Tooltip:  toggleTip,
		}),
	})

	rightControls := pluginapi.UINode{
		ID:   "topbar_right",
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Gap:         8,
			Align:       "center",
			NoFillWidth: true,
			Wrap:        true,
		}),
		Children: rightKids,
	}

	return pluginapi.UINode{
		ID:   "top_bar",
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 2, 0},
			BorderToken: "ink",
			PaddingH:    14,
			PaddingV:    8,
			Gap:         8,
			Align:       "center",
			Justify:     "between",
			Wrap:        true,
		}),
		Children: []pluginapi.UINode{leftGroup, rightControls},
	}
}

func formatMetaSummaryLine(m *engine.VideoMetadata) string {
	if m == nil {
		return ""
	}
	parts := []string{nonEmptyStr(m.Uploader, "Media")}
	if m.Duration > 0 {
		parts = append(parts, FormatTimestamp(m.Duration))
	}
	if spec := bestVideoSpecLine(m); spec != "" {
		parts = append(parts, spec)
	}
	return strings.Join(parts, " · ")
}

func formatMetaSummaryTooltip(m *engine.VideoMetadata) string {
	if m == nil {
		return ""
	}
	line := formatMetaSummaryLine(m)
	if line == "" {
		return m.Title
	}
	return m.Title + " · " + line
}

func bestVideoSpecLine(m *engine.VideoMetadata) string {
	if m == nil {
		return ""
	}
	var bestH int
	var bestFPS float64
	for _, f := range m.Formats {
		if f.VCodec != "" && f.VCodec != "none" && f.Height > bestH {
			bestH = f.Height
			bestFPS = f.FPS
		}
	}
	if bestH <= 0 {
		return ""
	}
	if bestFPS > 0 {
		return fmt.Sprintf("%dp %.0ffps", bestH, bestFPS)
	}
	return fmt.Sprintf("%dp", bestH)
}

func renderLoadingModal(s State) pluginapi.UINode {
	sub := pluginapi.RedactURL(strings.TrimSpace(s.LoadingURL))
	if sub == "" {
		sub = pluginapi.RedactURL(strings.TrimSpace(s.URL))
	}
	return pluginapi.UINode{
		ID:   "loading_modal",
		Kind: pluginapi.UINodeDialog,
		Props: mustProps(pluginapi.UIDialogProps{
			Title:       "Loading video…",
			Subtitle:    pluginapi.TruncateUTF8(sub, 64),
			Open:        true,
			Blocking:    true,
			Width:       420,
			BorderWidth: 3,
			Shadow:      [2]int{6, 6},
			Padding:     20,
		}),
		Children: []pluginapi.UINode{
			{
				ID:   "loading_prog",
				Kind: pluginapi.UINodeProgress,
				Props: mustProps(pluginapi.UIProgressProps{
					Done:  0,
					Total: 0,
					Label: "Fetching formats, chapters & storyboard…",
				}),
			},
			{
				ID:   "loading_modal_acts",
				Kind: pluginapi.UINodeRow,
				Props: mustProps(pluginapi.UIContainerProps{
					Justify: "end",
					Align:   "center",
				}),
				Children: []pluginapi.UINode{
					{
						ID:   "btn_cancel_load",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label:   "Cancel",
							Variant: "secondary",
						}),
					},
				},
			},
		},
	}
}

func renderNeedBanner(id, msg, btnLabel string, downloading bool, pct float64, dlMsg, cancelID string) pluginapi.UINode {
	var children []pluginapi.UINode
	if downloading {
		if pct < 0 {
			pct = 0
		} else if pct > 100 {
			pct = 100
		}
		children = []pluginapi.UINode{
			{
				ID:   id + "_prog",
				Kind: pluginapi.UINodeProgress,
				Props: mustProps(pluginapi.UIProgressProps{
					Done:  pct,
					Total: 100,
					Label: nonEmptyStr(dlMsg, btnLabel+"…"),
				}),
			},
			{
				ID:   cancelID,
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label:   "Cancel",
					Variant: "secondary",
				}),
			},
		}
	} else {
		children = []pluginapi.UINode{
			{
				ID:   id + "_txt",
				Kind: pluginapi.UINodeText,
				Props: mustProps(pluginapi.UITextProps{
					Text:    msg,
					Variant: "body",
					Grow:    true,
				}),
			},
			{
				ID:   id + "_btn",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label:   btnLabel,
					Variant: "primary",
				}),
			},
		}
	}
	return pluginapi.UINode{
		ID:   id,
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "field_support",
			BorderSides: [4]int{0, 0, 2, 0},
			BorderToken: "ink",
			PaddingH:    14,
			PaddingV:    8,
			Gap:         12,
			Align:       "center",
			Justify:     "between",
		}),
		Children: children,
	}
}

func formatErrorBannerMsg(msg string) string {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(msg)), "error") {
		return "Error: " + msg
	}
	return msg
}

func statusBox(id, tone, msg string) pluginapi.UINode {
	return pluginapi.UINode{
		ID:   id,
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			Padding:     10,
			BorderSides: [4]int{0, 0, 2, 4},
			BorderToken: tone,
		}),
		Children: []pluginapi.UINode{
			{
				ID:   id + "_txt",
				Kind: pluginapi.UINodeText,
				Props: mustProps(pluginapi.UITextProps{
					Text:    msg,
					Variant: "body",
				}),
			},
		},
	}
}

func dividerNode(id string) pluginapi.UINode {
	return pluginapi.UINode{
		ID:   id,
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Height:  2,
			Surface: "ground",
		}),
	}
}

func stageAvailWidth(s State, stacked bool) int {
	railW := int(s.RailWidth)
	if railW <= 0 {
		railW = 320
	}
	if s.RailCollapsed {
		railW = 48
	}
	availW := maxInt(260, s.ViewportW-railW-40)
	if stacked {
		availW = maxInt(240, s.ViewportW-44)
	}
	return availW
}

func renderMonitorStage(s State) pluginapi.UINode {
	stacked := s.ViewportW > 0 && s.ViewportW < 680
	availW := stageAvailWidth(s, stacked)
	cardW := minInt(480, availW)

	if s.Meta == nil {
		emptyW := minInt(440, availW)
		return pluginapi.UINode{
			ID:   "monitor_stage",
			Kind: pluginapi.UINodeColumn,
			Props: mustProps(pluginapi.UIContainerProps{
				Surface:    "ground",
				Grow:       !stacked,
				FillHeight: !stacked,
				Padding:    16,
				Align:      "center",
				Justify:    "center",
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "stage_empty",
					Kind: pluginapi.UINodeEmpty,
					Props: mustProps(pluginapi.UIEmptyProps{
						Title:       "YouTube Advanced Studio",
						Subtitle:    "Paste a YouTube or media URL above and press Enter or Load to play, trim, and export.",
						Icon:        "film",
						IconSize:    36,
						Width:       emptyW,
						BorderWidth: 2,
					}),
				},
			},
		}
	}

	m := s.Meta
	if m.IsPlaylist && m.Duration <= 0 {
		return pluginapi.UINode{
			ID:   "monitor_stage",
			Kind: pluginapi.UINodeColumn,
			Props: mustProps(pluginapi.UIContainerProps{
				Surface:    "ground",
				Grow:       !stacked,
				FillHeight: !stacked,
				Padding:    16,
				Align:      "center",
				Justify:    "center",
			}),
			Children: []pluginapi.UINode{renderPlaylistMonitorCard(s, minInt(500, availW))},
		}
	}

	var stageChild pluginapi.UINode
	pad := 0
	var align, justify string

	switch {
	case s.VideoPreviewMode == "off":
		stageChild = renderPreviewOffCard(s, cardW)
		pad, align, justify = 20, "center", "center"
	case !s.PreviewLoaded:
		stageChild = renderPreviewDeferredCard(s, cardW)
		pad, align, justify = 20, "center", "center"
	case s.PreviewProxyLoading:
		stageChild = renderPreviewDownloadingCard(s, cardW)
		pad, align, justify = 20, "center", "center"
	case s.FullscreenOpen && hasPlayableVideo(s):
		stageChild = pluginapi.UINode{
			ID:   "video_fs_placeholder",
			Kind: pluginapi.UINodeColumn,
			Props: mustProps(pluginapi.UIContainerProps{
				Fill:    !stacked,
				Height:  240,
				Surface: "ground",
				Align:   "center",
				Justify: "center",
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "video_fs_ph_txt",
					Kind: pluginapi.UINodeText,
					Props: mustProps(pluginapi.UITextProps{
						Text:    "Playing in Fullscreen Monitor…",
						Variant: "muted",
					}),
				},
			},
		}
	case hasWebPreview(s):
		stageChild = buildWebPreviewStage(s, stacked)
	case hasPlayableVideo(s):
		if stacked {
			vidH := minInt(360, maxInt(220, (s.ViewportW*9)/16))
			stageChild = buildVideoPlayerNode(s, 0, vidH, false)
		} else {
			stageChild = buildVideoPlayerNode(s, 0, 0, true)
		}
	default:
		stageChild = renderStreamFallbackCard(s, cardW)
		pad, align, justify = 20, "center", "center"
	}

	return pluginapi.UINode{
		ID:   "monitor_stage",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:    "ground",
			Grow:       !stacked,
			FillHeight: !stacked,
			Padding:    pad,
			Gap:        0,
			Align:      align,
			Justify:    justify,
		}),
		Children: []pluginapi.UINode{stageChild},
	}
}

func buildVideoPlayerNode(s State, w, h int, fill bool) pluginapi.UINode {
	src := s.VideoStreamURL
	if s.LocalPreviewAsset != "" {
		src = "asset:" + s.LocalPreviewAsset
	}
	var loop bool
	var loopStart, loopEnd float64
	var clampStart, clampEnd float64
	if s.Meta != nil && s.Meta.Duration > 0 && s.EndSec > s.StartSec {
		clampStart = s.StartSec
		clampEnd = s.EndSec
		if s.LoopSelection {
			loop = true
			loopStart = s.StartSec
			loopEnd = s.EndSec
		}
	}
	poster := ""
	if s.ThumbAsset != "" {
		poster = "asset:" + s.ThumbAsset
	}
	vol := clampVolume(s.Volume)

	return pluginapi.UINode{
		ID:   "video_player",
		Kind: pluginapi.UINodeVideo,
		Props: mustProps(pluginapi.UIVideoProps{
			Src:        src,
			Fit:        "contain",
			Surface:    "stage",
			Width:      w,
			Height:     h,
			Fill:       fill,
			Borderless: true,
			Playing:    s.IsPlaying,
			PlaySeq:    s.PlaySeq,
			SeekSec:    s.SeekTargetSec,
			SeekSeq:    s.SeekSeq,
			Rate:       1.0,
			Volume:     &vol,
			Muted:      s.Muted,
			Loop:       loop,
			LoopStart:  loopStart,
			LoopEnd:    loopEnd,
			ClampStart: clampStart,
			ClampEnd:   clampEnd,
			Poster:     poster,
		}),
	}
}

func renderEmbedErrorCard(s State, stacked bool) pluginapi.UINode {
	availW := stageAvailWidth(s, stacked)
	cardW := minInt(480, availW)
	kids := make([]pluginapi.UINode, 0, 4)
	if s.ThumbAsset != "" {
		tw := maxInt(220, cardW-32)
		th := (tw * 9) / 16
		kids = append(kids, pluginapi.UINode{
			ID:   "embed_err_thumb",
			Kind: pluginapi.UINodeImage,
			Props: mustProps(pluginapi.UIImageProps{
				Src:    "asset:" + s.ThumbAsset,
				Fit:    "cover",
				Width:  tw,
				Height: th,
			}),
		})
	}
	actions := []pluginapi.UINode{
		{
			ID:   "btn_dl_preview_proxy",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    "Download 360p Preview",
				Icon:     "film",
				Variant:  "primary",
				Disabled: !s.HasYTDLP,
			}),
		},
	}
	if s.VideoStreamURL != "" || (s.Meta != nil && s.Meta.PlayableURL != "") {
		actions = append(actions, pluginapi.UINode{
			ID:   "btn_retry_stream",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Retry Stream",
				Variant: "secondary",
			}),
		})
	}
	actions = append(actions, pluginapi.UINode{
		ID:   "btn_reload_web_preview",
		Kind: pluginapi.UINodeButton,
		Props: mustProps(pluginapi.UIButtonProps{
			Label:   "Reload Web Preview",
			Variant: "ghost",
		}),
	})
	kids = append(kids,
		pluginapi.UINode{
			ID:   "embed_err_title",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:       s.Meta.Title,
				Variant:    "heading",
				SingleLine: true,
				Tooltip:    s.Meta.Title,
			}),
		},
		pluginapi.UINode{
			ID:   "embed_err_msg",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:    nonEmptyStr(s.EmbedErrMsg, "YouTube web embedding is unavailable for this video."),
				Variant: "muted",
				Align:   "center",
			}),
		},
		pluginapi.UINode{
			ID:       "embed_err_actions",
			Kind:     pluginapi.UINodeRow,
			Props:    mustProps(pluginapi.UIContainerProps{Gap: 8, Align: "center", Justify: "center", Wrap: true}),
			Children: actions,
		},
	)
	card := pluginapi.UINode{
		ID:   "stage_embed_error",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			BorderSize:  2,
			BorderToken: "danger",
			Padding:     20,
			Gap:         12,
			Width:       cardW,
			Align:       "center",
		}),
		Children: kids,
	}
	return pluginapi.UINode{
		ID:   "web_preview_wrap",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:    "ground",
			Fill:       !stacked,
			FillHeight: !stacked,
			Padding:    20,
			Align:      "center",
			Justify:    "center",
		}),
		Children: []pluginapi.UINode{card},
	}
}

func fallbackBannerText(s State) string {
	switch s.FallbackReason {
	case "stream_error":
		return "Native playback failed (" + nonEmptyStr(s.VideoErr, "stream error") + ") — switched to YouTube Web Preview."
	default:
		return "Native stream isn't supported for this video (split DASH audio/video) — using YouTube Web Preview."
	}
}

func buildWebPreviewStage(s State, stacked bool) pluginapi.UINode {
	if s.EmbedErrCode != 0 {
		return renderEmbedErrorCard(s, stacked)
	}

	wvProps := pluginapi.UIWebViewProps{
		Src:        s.EmbedPreviewURL,
		Surface:    "stage",
		Borderless: true,
	}
	if stacked {
		wvProps.Height = minInt(360, maxInt(220, (s.ViewportW*9)/16))
	} else {
		wvProps.Fill = true
	}

	barActions := []pluginapi.UINode{
		{
			ID:   "btn_dl_preview_proxy",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    "Download 360p Preview",
				Icon:     "film",
				Variant:  "secondary",
				Height:   28,
				PaddingX: 10,
				PaddingY: 3,
				Disabled: !s.HasYTDLP,
			}),
		},
	}
	if s.VideoStreamURL != "" || (s.Meta != nil && s.Meta.PlayableURL != "") {
		barActions = append(barActions, pluginapi.UINode{
			ID:   "btn_retry_stream",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    "Retry Stream",
				Variant:  "ghost",
				Height:   28,
				PaddingX: 10,
				PaddingY: 3,
			}),
		})
	}

	showFallbackBanner := s.FallbackReason != "" && !s.FallbackBannerDismissed
	children := make([]pluginapi.UINode, 0, 2)
	if showFallbackBanner {
		bannerActions := append(append([]pluginapi.UINode(nil), barActions...), pluginapi.UINode{
			ID:   "btn_dismiss_fallback_banner",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    "Dismiss notice",
				Icon:     "close",
				IconOnly: true,
				Variant:  "ghost",
				Width:    28,
				Height:   28,
				Tooltip:  "Dismiss notice",
			}),
		})
		children = append(children, pluginapi.UINode{
			ID:   "web_fallback_banner",
			Kind: pluginapi.UINodeRow,
			Props: mustProps(pluginapi.UIContainerProps{
				Surface:     "paper",
				BorderSides: [4]int{0, 0, 2, 4},
				BorderToken: "warning",
				PaddingH:    12,
				PaddingV:    8,
				Gap:         8,
				Align:       "center",
				Justify:     "between",
				Wrap:        true,
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "web_fallback_txt",
					Kind: pluginapi.UINodeText,
					Props: mustProps(pluginapi.UITextProps{
						Text: fallbackBannerText(s),
						Grow: true,
					}),
				},
				{
					ID:   "web_fallback_actions",
					Kind: pluginapi.UINodeRow,
					Props: mustProps(pluginapi.UIContainerProps{
						Gap:         6,
						Align:       "center",
						NoFillWidth: true,
						Wrap:        true,
					}),
					Children: bannerActions,
				},
			},
		})
	}

	children = append(children, pluginapi.UINode{
		ID:    "web_preview",
		Kind:  pluginapi.UINodeWebView,
		Props: mustProps(wvProps),
	})

	if !showFallbackBanner {
		children = append(children, pluginapi.UINode{
			ID:   "web_preview_bar",
			Kind: pluginapi.UINodeRow,
			Props: mustProps(pluginapi.UIContainerProps{
				Surface:     "paper",
				BorderSides: [4]int{1, 0, 0, 0},
				BorderToken: "quiet",
				PaddingH:    12,
				PaddingV:    6,
				Gap:         8,
				Align:       "center",
				Justify:     "between",
				Wrap:        true,
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "web_preview_hint",
					Kind: pluginapi.UINodeText,
					Props: mustProps(pluginapi.UITextProps{
						Text:    "YouTube Web Preview · Native controls active · Download 360p for 60fps local scrubbing",
						Variant: "muted",
						Grow:    true,
					}),
				},
				{
					ID:   "web_preview_actions",
					Kind: pluginapi.UINodeRow,
					Props: mustProps(pluginapi.UIContainerProps{
						Gap:         6,
						Align:       "center",
						NoFillWidth: true,
						Wrap:        true,
					}),
					Children: barActions,
				},
			},
		})
	}

	return pluginapi.UINode{
		ID:   "web_preview_wrap",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:    "ground",
			Fill:       !stacked,
			FillHeight: !stacked,
			Gap:        0,
		}),
		Children: children,
	}
}

func renderPlaylistMonitorCard(s State, cardW int) pluginapi.UINode {
	m := s.Meta
	kids := []pluginapi.UINode{
		{
			ID:   "pl_badge",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:       fmt.Sprintf("PLAYLIST · %d ITEMS", m.PlaylistCount),
				FontSize:   11,
				FontWeight: 700,
				Variant:    "accent",
			}),
		},
		{
			ID:   "pl_title",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:       m.Title,
				Variant:    "heading",
				SingleLine: true,
				Tooltip:    m.Title,
			}),
		},
		{
			ID:   "pl_uploader",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:    nonEmptyStr(m.Uploader, "Playlist ready for batch download"),
				Variant: "muted",
			}),
		},
	}
	if s.ThumbAsset != "" {
		thumbW := minInt(360, cardW-32)
		thumbH := (thumbW * 9) / 16
		kids = append(kids, pluginapi.UINode{
			ID:   "pl_thumb_img",
			Kind: pluginapi.UINodeImage,
			Props: mustProps(pluginapi.UIImageProps{
				Src:    "asset:" + s.ThumbAsset,
				Fit:    "cover",
				Width:  thumbW,
				Height: thumbH,
			}),
		})
	}
	kids = append(kids, pluginapi.UINode{
		ID:   "pl_hint",
		Kind: pluginapi.UINodeText,
		Props: mustProps(pluginapi.UITextProps{
			Text:     "Use Playlist Items (e.g. 1-5,7) in the sidebar to download a subset, or click Export for all.",
			Variant:  "muted",
			FontSize: 12,
			Align:    "center",
		}),
	})
	return pluginapi.UINode{
		ID:   "playlist_card",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			BorderSize:  2,
			BorderToken: "ink",
			Shadow:      [2]int{4, 4},
			Padding:     16,
			Gap:         10,
			Width:       cardW,
			Align:       "center",
		}),
		Children: kids,
	}
}

func renderPreviewOffCard(s State, w int) pluginapi.UINode {
	kids := make([]pluginapi.UINode, 0, 4)
	if s.ThumbAsset != "" {
		tw := maxInt(220, w-32)
		th := (tw * 9) / 16
		kids = append(kids, pluginapi.UINode{
			ID:   "stage_off_thumb",
			Kind: pluginapi.UINodeImage,
			Props: mustProps(pluginapi.UIImageProps{
				Src:    "asset:" + s.ThumbAsset,
				Fit:    "cover",
				Width:  tw,
				Height: th,
			}),
		})
	}
	kids = append(kids,
		pluginapi.UINode{
			ID:   "stage_preview_off_title",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:       s.Meta.Title,
				Variant:    "heading",
				SingleLine: true,
				Tooltip:    s.Meta.Title,
			}),
		},
		pluginapi.UINode{
			ID:   "stage_preview_off_meta",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:        formatMetaSummaryLine(s.Meta),
				Variant:     "muted",
				TabularNums: true,
				Align:       "center",
			}),
		},
		pluginapi.UINode{
			ID:   "stage_preview_off_hint",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:    "In-app video player is off in Settings.",
				Variant: "muted",
				Align:   "center",
			}),
		},
	)
	return pluginapi.UINode{
		ID:   "stage_preview_off",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			BorderSize:  1,
			BorderToken: "quiet",
			Padding:     16,
			Gap:         8,
			Width:       w,
			Align:       "center",
		}),
		Children: kids,
	}
}

func renderPreviewDeferredCard(s State, w int) pluginapi.UINode {
	kids := make([]pluginapi.UINode, 0, 5)
	if s.ThumbAsset != "" {
		tw := maxInt(220, w-32)
		th := (tw * 9) / 16
		kids = append(kids, pluginapi.UINode{
			ID:   "stage_def_thumb",
			Kind: pluginapi.UINodeImage,
			Props: mustProps(pluginapi.UIImageProps{
				Src:    "asset:" + s.ThumbAsset,
				Fit:    "cover",
				Width:  tw,
				Height: th,
			}),
		})
	}
	kids = append(kids,
		pluginapi.UINode{
			ID:   "stage_deferred_title",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:       s.Meta.Title,
				Variant:    "heading",
				SingleLine: true,
				Tooltip:    s.Meta.Title,
			}),
		},
		pluginapi.UINode{
			ID:   "stage_deferred_meta",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:        formatMetaSummaryLine(s.Meta),
				Variant:     "muted",
				TabularNums: true,
				Align:       "center",
			}),
		},
		pluginapi.UINode{
			ID:   "btn_load_preview",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Load Video Preview",
				Icon:    "play",
				Variant: "primary",
			}),
		},
	)
	return pluginapi.UINode{
		ID:   "stage_preview_deferred",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			BorderSize:  1,
			BorderToken: "quiet",
			Padding:     16,
			Gap:         10,
			Width:       w,
			Align:       "center",
		}),
		Children: kids,
	}
}

func renderPreviewDownloadingCard(s State, w int) pluginapi.UINode {
	pct := s.PreviewProxyPct
	if pct < 0 {
		pct = 0
	} else if pct > 100 {
		pct = 100
	}
	return pluginapi.UINode{
		ID:   "stage_preview_downloading",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			BorderSize:  1,
			BorderToken: "quiet",
			Padding:     20,
			Gap:         12,
			Width:       w,
			Align:       "center",
		}),
		Children: []pluginapi.UINode{
			{
				ID:   "stage_dl_title",
				Kind: pluginapi.UINodeText,
				Props: mustProps(pluginapi.UITextProps{
					Text:       s.Meta.Title,
					Variant:    "heading",
					SingleLine: true,
				}),
			},
			{
				ID:   "preview_dl_prog",
				Kind: pluginapi.UINodeProgress,
				Props: mustProps(pluginapi.UIProgressProps{
					Done:  pct,
					Total: 100,
					Label: nonEmptyStr(s.PreviewProxyMsg, "Downloading 360p preview…"),
				}),
			},
			{
				ID:   "btn_cancel_preview_dl",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label:   "Cancel",
					Variant: "secondary",
				}),
			},
		},
	}
}

func renderStreamFallbackCard(s State, w int) pluginapi.UINode {
	kids := make([]pluginapi.UINode, 0, 5)
	if s.ThumbAsset != "" {
		tw := maxInt(220, w-32)
		th := (tw * 9) / 16
		kids = append(kids, pluginapi.UINode{
			ID:   "stage_fb_thumb",
			Kind: pluginapi.UINodeImage,
			Props: mustProps(pluginapi.UIImageProps{
				Src:    "asset:" + s.ThumbAsset,
				Fit:    "cover",
				Width:  tw,
				Height: th,
			}),
		})
	}
	reason := "Direct stream unavailable for this format. Download a fast 360p preview to play inside the studio."
	if s.VideoErr != "" {
		reason = "Stream playback unavailable (" + s.VideoErr + "). Download a local 360p preview or retry."
	}
	var actions []pluginapi.UINode
	actions = append(actions, pluginapi.UINode{
		ID:   "btn_dl_preview_proxy",
		Kind: pluginapi.UINodeButton,
		Props: mustProps(pluginapi.UIButtonProps{
			Label:    "Download 360p Preview",
			Icon:     "film",
			Variant:  "primary",
			Disabled: !s.HasYTDLP,
		}),
	})
	if s.EmbedPreviewURL != "" {
		actions = append(actions, pluginapi.UINode{
			ID:   "btn_use_web_preview",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Use Web Preview",
				Icon:    "play",
				Variant: "secondary",
			}),
		})
	}
	if s.VideoStreamURL != "" {
		actions = append(actions, pluginapi.UINode{
			ID:   "btn_retry_stream",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Retry Stream",
				Variant: "secondary",
			}),
		})
	}
	kids = append(kids,
		pluginapi.UINode{
			ID:   "stage_fb_title",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:       s.Meta.Title,
				Variant:    "heading",
				SingleLine: true,
				Tooltip:    s.Meta.Title,
			}),
		},
		pluginapi.UINode{
			ID:   "stage_fb_reason",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:    reason,
				Variant: "muted",
				Align:   "center",
			}),
		},
		pluginapi.UINode{
			ID:   "stage_fb_acts",
			Kind: pluginapi.UINodeRow,
			Props: mustProps(pluginapi.UIContainerProps{
				Gap:     8,
				Wrap:    true,
				Align:   "center",
				Justify: "center",
			}),
			Children: actions,
		},
	)
	return pluginapi.UINode{
		ID:   "stage_stream_fallback",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			BorderSize:  1,
			BorderToken: "quiet",
			Padding:     16,
			Gap:         10,
			Width:       w,
			Align:       "center",
		}),
		Children: kids,
	}
}

func playButtonState(s State) (label, icon string) {
	switch {
	case s.IsPlaying:
		return "Pause", "pause"
	case s.PlayEnded:
		return "Replay", "play"
	case s.PlayheadSec > 0.15:
		return "Resume", "play"
	default:
		return "Play", "play"
	}
}

func renderFullscreenTransportRow(s State) pluginapi.UINode {
	dur := 0.0
	if s.Meta != nil {
		dur = s.Meta.Duration
	}
	playLabel, playIcon := playButtonState(s)
	canSaveHD := s.HasFFmpeg && s.Meta != nil && s.Meta.StreamURL != ""
	muteIcon := "volume"
	muteTip := "Mute (M)"
	if s.Muted {
		muteIcon = "volume-mute"
		muteTip = "Unmute (M)"
	}

	return pluginapi.UINode{
		ID:   "fs_transport_row",
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Gap:     6,
			Align:   "center",
			Justify: "center",
			Wrap:    true,
		}),
		Children: []pluginapi.UINode{
			{
				ID:   "fs_skip_back",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label: "-5s", Variant: "ghost", Height: 28, PaddingX: 7, PaddingY: 3,
					Tooltip: "Back 5 seconds (J)",
				}),
			},
			{
				ID:   "fs_play_pause",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label: playLabel, Icon: playIcon, Variant: "primary", Height: 30, PaddingX: 12, PaddingY: 4,
					Tooltip: "Play / Pause / Resume (Space or K)",
				}),
			},
			{
				ID:   "fs_stop",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label: "Stop", Variant: "ghost", Height: 28, PaddingX: 8, PaddingY: 3,
					Tooltip: "Stop and reset to start",
				}),
			},
			{
				ID:   "fs_skip_fwd",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label: "+5s", Variant: "ghost", Height: 28, PaddingX: 7, PaddingY: 3,
					Tooltip: "Forward 5 seconds (L)",
				}),
			},
			{
				ID:   "fs_timecode",
				Kind: pluginapi.UINodeText,
				Props: mustProps(pluginapi.UITextProps{
					Text:          fmt.Sprintf("%s / %s", FormatTimecodePrecise(s.PlayheadSec), FormatTimecodePrecise(dur)),
					Variant:       "body",
					TabularNums:   true,
					FontWeight:    600,
					BindVideoTime: "video_player",
					BindDuration:  dur,
				}),
			},
			{
				ID:   "fs_mark_in",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{Label: "[ IN", Variant: "ghost", Tooltip: "Set IN point (I)"}),
			},
			{
				ID:   "fs_mark_out",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{Label: "OUT ]", Variant: "ghost", Tooltip: "Set OUT point (O)"}),
			},
			{
				ID:   "fs_loop_toggle",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{Label: "Loop", Icon: "repeat", Variant: "ghost", Selected: s.LoopSelection, Tooltip: "Loop [IN, OUT] (Shift+L)"}),
			},
			{
				ID:   "fs_mute_toggle",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label: "Mute", Icon: muteIcon, IconOnly: true, Variant: "ghost", Width: 28, Height: 28,
					Selected: s.Muted, Tooltip: muteTip,
				}),
			},
			{
				ID:   "fs_vol_slider",
				Kind: pluginapi.UINodeSlider,
				Props: mustProps(pluginapi.UISliderProps{
					Min: 0, Max: 1, Step: 0.05, Value: effectiveVolume(s), Width: 76,
				}),
			},
			{
				ID:   "fs_snapshot_hd",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label:    "Save HD Snapshot",
					Icon:     "camera",
					IconOnly: true,
					Variant:  "ghost",
					Width:    30,
					Height:   30,
					Disabled: !canSaveHD,
					Tooltip:  "Save HD Snapshot (S)",
				}),
			},
		},
	}
}

func renderFullscreenDialog(s State) pluginapi.UINode {
	w := s.ViewportW - 80
	if w < 480 {
		w = 480
	}
	h := s.ViewportH - 220
	if h < 260 {
		h = 260
	}
	return pluginapi.UINode{
		ID:   "fs_dialog",
		Kind: pluginapi.UINodeDialog,
		Props: mustProps(pluginapi.UIDialogProps{
			Title:       pluginapi.TruncateUTF8(s.Meta.Title, 64),
			Subtitle:    formatMetaSummaryLine(s.Meta),
			Open:        true,
			Blocking:    false,
			Width:       4096,
			MaxWidth:    4096,
			BorderWidth: 2,
			Shadow:      [2]int{4, 4},
			Padding:     12,
		}),
		Children: []pluginapi.UINode{
			{
				ID:   "fs_stage_col",
				Kind: pluginapi.UINodeColumn,
				Props: mustProps(pluginapi.UIContainerProps{
					Gap:     12,
					Grow:    true,
					Align:   "center",
					Justify: "center",
				}),
				Children: []pluginapi.UINode{
					buildVideoPlayerNode(s, w, h, false),
					renderFullscreenTransportRow(s),
				},
			},
		},
	}
}

func renderInspectorSidebar(s State) pluginapi.UINode {
	if s.RailCollapsed {
		return pluginapi.UINode{
			ID:   "inspector_collapsed",
			Kind: pluginapi.UINodeColumn,
			Props: mustProps(pluginapi.UIContainerProps{
				Width:       48,
				FillHeight:  true,
				PaddingV:    12,
				Gap:         12,
				Align:       "center",
				Surface:     "paper",
				BorderSides: [4]int{0, 0, 0, 2},
				BorderToken: "ink",
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "btn_rail_expand",
					Kind: pluginapi.UINodeButton,
					Props: mustProps(pluginapi.UIButtonProps{
						Label:    "Expand Inspector",
						Icon:     "collapse-left",
						IconOnly: true,
						Variant:  "ghost",
						Width:    32,
						Height:   32,
						Tooltip:  "Expand Inspector",
					}),
				},
				{
					ID:   "rail_col_ic",
					Kind: pluginapi.UINodeIcon,
					Props: mustProps(pluginapi.UIIconProps{
						Name: "sliders",
						Size: 18,
						Tone: "accent",
					}),
				},
				{
					ID:   "rail_col_cnt",
					Kind: pluginapi.UINodeText,
					Props: mustProps(pluginapi.UITextProps{
						Text:        fmt.Sprintf("%d", len(s.QueueItems)),
						FontSize:    12,
						FontWeight:  700,
						TabularNums: true,
					}),
				},
			},
		}
	}

	activeTab := s.ActiveTab
	if activeTab != "queue" {
		activeTab = "inspector"
	}

	tabsNode := pluginapi.UINode{
		ID:   "main_tabs",
		Kind: pluginapi.UINodeTabs,
		Props: mustProps(pluginapi.UITabsProps{
			Active:  activeTab,
			Compact: true,
			Tabs: []pluginapi.SurfaceOption{
				{Label: "Download", Value: "inspector"},
				{Label: fmt.Sprintf("Queue (%d)", len(s.QueueItems)), Value: "queue"},
			},
		}),
	}

	var scrollChildren []pluginapi.UINode
	if s.ErrorMsg != "" {
		scrollChildren = append(scrollChildren, statusBox("err_banner", "danger", formatErrorBannerMsg(s.ErrorMsg)))
	} else if s.PreviewError != "" {
		scrollChildren = append(scrollChildren, statusBox("prev_err_banner", "danger", formatErrorBannerMsg(s.PreviewError)))
	} else if s.PreviewNote != "" {
		scrollChildren = append(scrollChildren, statusBox("trim_partial_note", "warning", s.PreviewNote))
	} else if s.StatusMsg != "" {
		scrollChildren = append(scrollChildren, statusBox("status_banner", "accent", s.StatusMsg))
	}

	if activeTab == "queue" {
		scrollChildren = append(scrollChildren, renderQueuePanel(s))
	} else {
		scrollChildren = append(scrollChildren, renderInspectorPanel(s))
	}

	stacked := s.ViewportW > 0 && s.ViewportW < 680
	scrollKind := pluginapi.UINodeScroll
	borderSides := [4]int{0, 0, 0, 2}
	if stacked {
		scrollKind = pluginapi.UINodeColumn
		borderSides = [4]int{2, 0, 0, 0}
	}

	return pluginapi.UINode{
		ID:   "rail_container",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			FillHeight:  !stacked,
			Gap:         0,
			Surface:     "paper",
			BorderSides: borderSides,
			BorderToken: "ink",
		}),
		Children: []pluginapi.UINode{
			{
				ID:   "rail_tabs_hdr",
				Kind: pluginapi.UINodeRow,
				Props: mustProps(pluginapi.UIContainerProps{
					PaddingH:    10,
					PaddingV:    8,
					Surface:     "paper",
					BorderSides: [4]int{0, 0, 1, 0},
					BorderToken: "quiet",
				}),
				Children: []pluginapi.UINode{tabsNode},
			},
			{
				ID:   "rail_scroll",
				Kind: scrollKind,
				Props: mustProps(pluginapi.UIContainerProps{
					Surface: "paper",
					Padding: 14,
					Gap:     10,
					Grow:    !stacked,
				}),
				Children: scrollChildren,
			},
			renderSidebarFooter(s),
		},
	}
}

func effectiveOutputKind(s State) string {
	switch s.OutputKind {
	case "audio", "transcript":
		return s.OutputKind
	case "video":
		return "video"
	}
	if s.TranscriptOnly || s.OutputFormat == "txt" || s.OutputFormat == "srt" || s.OutputFormat == "vtt" {
		return "transcript"
	}
	if s.VideoStream == "none" || s.OutputFormat == "mp3" || s.OutputFormat == "m4a" || s.OutputFormat == "wav" || s.OutputFormat == "flac" {
		return "audio"
	}
	return "video"
}

func renderInspectorPanel(s State) pluginapi.UINode {
	kind := effectiveOutputKind(s)
	var formatOpts []pluginapi.SurfaceOption
	switch kind {
	case "audio":
		formatOpts = []pluginapi.SurfaceOption{
			{Label: "MP3 (Audio)", Value: "mp3"},
			{Label: "M4A (AAC Audio)", Value: "m4a"},
			{Label: "WAV (Lossless)", Value: "wav"},
			{Label: "FLAC (Lossless)", Value: "flac"},
		}
	case "transcript":
		formatOpts = []pluginapi.SurfaceOption{
			{Label: "TXT (Clean Text)", Value: "txt"},
			{Label: "SRT (Subtitles)", Value: "srt"},
			{Label: "VTT (WebVTT)", Value: "vtt"},
		}
	default:
		formatOpts = []pluginapi.SurfaceOption{
			{Label: "MP4 (Universal)", Value: "mp4"},
			{Label: "MKV (Matroska)", Value: "mkv"},
			{Label: "WebM (Web)", Value: "webm"},
			{Label: "GIF (Animated)", Value: "gif"},
		}
	}

	children := []pluginapi.UINode{
		{
			ID:   "output_kind",
			Kind: pluginapi.UINodeSelect,
			Props: mustProps(pluginapi.UISelectProps{
				Label: "Output",
				Value: kind,
				Style: "chips",
				Options: []pluginapi.SurfaceOption{
					{Label: "Video", Value: "video"},
					{Label: "Audio", Value: "audio"},
					{Label: "Transcript", Value: "transcript"},
				},
			}),
		},
		{
			ID:   "output_format",
			Kind: pluginapi.UINodeSelect,
			Props: mustProps(pluginapi.UISelectProps{
				Label:   "Format",
				Value:   s.OutputFormat,
				Style:   "dropdown",
				Options: formatOpts,
			}),
		},
	}

	switch kind {
	case "video":
		if s.OutputFormat != "gif" {
			children = append(children, pluginapi.UINode{
				ID:   "video_stream",
				Kind: pluginapi.UINodeSelect,
				Props: mustProps(pluginapi.UISelectProps{
					Label: "Quality",
					Value: s.VideoStream,
					Style: "dropdown",
					Options: []pluginapi.SurfaceOption{
						{Label: "Auto (Best Video)", Value: "bestvideo"},
						{Label: "4K (2160p)", Value: "bestvideo[height<=2160]"},
						{Label: "1440p (2K)", Value: "bestvideo[height<=1440]"},
						{Label: "1080p (Full HD)", Value: "bestvideo[height<=1080]"},
						{Label: "720p (HD)", Value: "bestvideo[height<=720]"},
						{Label: "480p (SD)", Value: "bestvideo[height<=480]"},
					},
				}),
			})
		}
	case "audio":
		if s.OutputFormat == "mp3" || s.OutputFormat == "m4a" || s.OutputFormat == "auto" {
			children = append(children, pluginapi.UINode{
				ID:   "audio_quality",
				Kind: pluginapi.UINodeSelect,
				Props: mustProps(pluginapi.UISelectProps{
					Label: "Audio Quality",
					Value: s.AudioQuality,
					Style: "dropdown",
					Options: []pluginapi.SurfaceOption{
						{Label: "Best (VBR 0)", Value: "0"},
						{Label: "320 kbps", Value: "320K"},
						{Label: "192 kbps", Value: "192K"},
						{Label: "128 kbps", Value: "128K"},
					},
				}),
			})
		}
	case "transcript":
		children = append(children, pluginapi.UINode{
			ID:   "write_auto_subs",
			Kind: pluginapi.UINodeToggle,
			Props: mustProps(pluginapi.UIToggleProps{
				Label:   "Include Auto Captions",
				Checked: s.WriteAutoSubs,
				Style:   "chip",
			}),
		})
		if subRow := renderSubLangChips(s); subRow != nil {
			children = append(children, *subRow)
		}
		children = append(children, pluginapi.UINode{
			ID:   "sub_langs_input",
			Kind: pluginapi.UINodeTextInput,
			Props: mustProps(pluginapi.UITextInputProps{
				Value:       s.CustomSubLangs,
				Placeholder: "Sub langs (e.g. en,id)",
			}),
		})
	}

	isPlaylist := s.Meta != nil && s.Meta.IsPlaylist
	if isPlaylist {
		children = append(children, pluginapi.UINode{
			ID:   "playlist_items",
			Kind: pluginapi.UINodeTextInput,
			Props: mustProps(pluginapi.UITextInputProps{
				Value:       s.PlaylistItems,
				Placeholder: "Playlist items (e.g. 1-5,7)",
			}),
		})
	}

	children = append(children, dividerNode("div_opts"))

	if kind != "transcript" {
		subsLabel := "Subtitles & SponsorBlock"
		if s.EmbedSubtitles || s.WriteAutoSubs || s.SponsorBlockMode != "none" {
			subsLabel += " · Active"
		}
		subsIcon := "chevron-down"
		if s.ShowSubsSB {
			subsIcon = "chevron-up"
		}
		children = append(children, pluginapi.UINode{
			ID:   "btn_toggle_subs_sb",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    subsLabel,
				Icon:     subsIcon,
				Variant:  "ghost",
				Selected: s.ShowSubsSB,
			}),
		})
		if s.ShowSubsSB {
			children = append(children, renderSubsSBPanel(s))
		}
	}

	advIcon := "chevron-down"
	advLabel := "Advanced"
	if s.ShowAdvanced {
		advIcon = "chevron-up"
		advLabel = "Hide Advanced"
	}
	children = append(children, pluginapi.UINode{
		ID:   "btn_toggle_advanced",
		Kind: pluginapi.UINodeButton,
		Props: mustProps(pluginapi.UIButtonProps{
			Label:    advLabel,
			Icon:     advIcon,
			Variant:  "ghost",
			Selected: s.ShowAdvanced,
		}),
	})
	if s.ShowAdvanced {
		children = append(children, renderAdvancedSection(s, !isPlaylist))
	}

	return pluginapi.UINode{
		ID:       "inspector_panel",
		Kind:     pluginapi.UINodeColumn,
		Props:    mustProps(pluginapi.UIContainerProps{Gap: 10}),
		Children: children,
	}
}

func renderSubLangChips(s State) *pluginapi.UINode {
	if s.Meta == nil || len(s.Meta.SubtitleLangs) == 0 {
		return nil
	}
	subChips := make([]pluginapi.UINode, 0, len(s.Meta.SubtitleLangs))
	for idx, sl := range s.Meta.SubtitleLangs {
		subChips = append(subChips, pluginapi.UINode{
			ID:   fmt.Sprintf("sub_chip_%d", idx),
			Kind: pluginapi.UINodeToggle,
			Props: mustProps(pluginapi.UIToggleProps{
				Label:   sl.Name,
				Checked: s.SelectedSubLangs[sl.Code],
				Style:   "chip",
			}),
		})
	}
	node := pluginapi.UINode{
		ID:       "sub_chips_row",
		Kind:     pluginapi.UINodeRow,
		Props:    mustProps(pluginapi.UIContainerProps{Wrap: true, Gap: 6}),
		Children: subChips,
	}
	return &node
}

func renderSubsSBPanel(s State) pluginapi.UINode {
	kids := []pluginapi.UINode{
		{
			ID:   "sub_toggles_row",
			Kind: pluginapi.UINodeRow,
			Props: mustProps(pluginapi.UIContainerProps{
				Wrap: true,
				Gap:  6,
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "embed_subtitles",
					Kind: pluginapi.UINodeToggle,
					Props: mustProps(pluginapi.UIToggleProps{
						Label:   "Subtitles",
						Checked: s.EmbedSubtitles,
						Style:   "chip",
					}),
				},
				{
					ID:   "write_auto_subs",
					Kind: pluginapi.UINodeToggle,
					Props: mustProps(pluginapi.UIToggleProps{
						Label:   "Auto Captions",
						Checked: s.WriteAutoSubs,
						Style:   "chip",
					}),
				},
			},
		},
	}
	if s.EmbedSubtitles || s.WriteAutoSubs {
		if subRow := renderSubLangChips(s); subRow != nil {
			kids = append(kids, *subRow)
		}
		kids = append(kids, pluginapi.UINode{
			ID:   "sub_langs_input",
			Kind: pluginapi.UINodeTextInput,
			Props: mustProps(pluginapi.UITextInputProps{
				Value:       s.CustomSubLangs,
				Placeholder: "Sub langs (e.g. en,id)",
			}),
		})
	}
	kids = append(kids, pluginapi.UINode{
		ID:   "sponsorblock_mode",
		Kind: pluginapi.UINodeSelect,
		Props: mustProps(pluginapi.UISelectProps{
			Label: "SponsorBlock",
			Value: s.SponsorBlockMode,
			Style: "dropdown",
			Options: []pluginapi.SurfaceOption{
				{Label: "Off", Value: "none"},
				{Label: "Remove Segments", Value: "remove"},
				{Label: "Mark Chapters", Value: "mark"},
			},
		}),
	})
	if s.SponsorBlockMode != "none" {
		cats := []string{"sponsor", "intro", "outro", "selfpromo", "interaction", "music_offtopic"}
		catNodes := make([]pluginapi.UINode, 0, len(cats))
		for _, c := range cats {
			catNodes = append(catNodes, pluginapi.UINode{
				ID:   "sb_cat_" + c,
				Kind: pluginapi.UINodeToggle,
				Props: mustProps(pluginapi.UIToggleProps{
					Label:   c,
					Checked: s.SponsorBlockCats[c],
					Style:   "chip",
				}),
			})
		}
		kids = append(kids, pluginapi.UINode{
			ID:       "sb_cats_row",
			Kind:     pluginapi.UINodeRow,
			Props:    mustProps(pluginapi.UIContainerProps{Wrap: true, Gap: 6}),
			Children: catNodes,
		})
	}
	return pluginapi.UINode{
		ID:   "subs_sb_panel",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "ground",
			BorderSize:  1,
			BorderToken: "quiet",
			Padding:     10,
			Gap:         8,
		}),
		Children: kids,
	}
}

func renderCmdDisclosure(s State) []pluginapi.UINode {
	cmdIcon := "chevron-down"
	cmdLabel := "yt-dlp Command"
	if s.ShowCmdPreview {
		cmdIcon = "chevron-up"
		cmdLabel = "Hide yt-dlp Command"
	}
	nodes := []pluginapi.UINode{
		{
			ID:   "btn_toggle_cmd",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    cmdLabel,
				Icon:     cmdIcon,
				Variant:  "ghost",
				Selected: s.ShowCmdPreview,
			}),
		},
	}
	if s.ShowCmdPreview && strings.TrimSpace(s.URL) != "" {
		opts := s.buildCurrentCommandOptions()
		cmdText := ""
		cmdVariant := "body"
		if preview, err := engine.FormatCommandPreview(s.YTDLPPath, opts); err == nil {
			cmdText = preview
		} else {
			cmdText = err.Error()
			cmdVariant = "danger"
		}
		nodes = append(nodes, pluginapi.UINode{
			ID:   "cmd_preview_box",
			Kind: pluginapi.UINodeColumn,
			Props: mustProps(pluginapi.UIContainerProps{
				Surface:     "paper",
				BorderSize:  1,
				BorderToken: "quiet",
				Padding:     8,
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "cmd_preview_txt",
					Kind: pluginapi.UINodeText,
					Props: mustProps(pluginapi.UITextProps{
						Text:     cmdText,
						Variant:  cmdVariant,
						FontSize: 12,
					}),
				},
			},
		})
	}
	return nodes
}

func renderSidebarFooter(s State) pluginapi.UINode {
	canExport := canExportCurrent(s)
	kids := make([]pluginapi.UINode, 0, 3)

	if s.Meta != nil {
		fullBytes, clipBytes := engine.EstimateClipBytes(s.Meta, s.VideoStream, s.AudioStream, s.OutputFormat, s.StartSec, s.EndSec)
		compatLabel, compatOK := engine.CodecCompatibility(s.Meta, s.VideoStream, s.AudioStream, s.OutputFormat)
		estLine := compatLabel
		if fullBytes > 0 {
			if clipBytes > 0 && clipBytes < fullBytes {
				estLine = fmt.Sprintf("Est. %s (Full %s) · %s", formatBytesHuman(clipBytes), formatBytesHuman(fullBytes), compatLabel)
			} else {
				estLine = fmt.Sprintf("Est. %s · %s", formatBytesHuman(fullBytes), compatLabel)
			}
		}
		estVariant := "muted"
		if !compatOK {
			estVariant = "warning"
		}
		kids = append(kids, pluginapi.UINode{
			ID:   "output_est_val",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:        estLine,
				Variant:     estVariant,
				FontSize:    11,
				TabularNums: true,
				SingleLine:  true,
			}),
		})
	}

	kids = append(kids, pluginapi.UINode{
		ID:   "output_dir_picker",
		Kind: pluginapi.UINodeDirPicker,
		Props: mustProps(pluginapi.UIDirPickerProps{
			Label: "Output Folder",
			Value: s.OutputDir,
		}),
	})

	var actionBtns []pluginapi.UINode
	if s.QueueRunning {
		actionBtns = append(actionBtns, pluginapi.UINode{
			ID:   "btn_cancel_queue",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Cancel",
				Variant: "danger",
				Icon:    "close",
				Grow:    true,
			}),
		})
	} else {
		actionBtns = append(actionBtns, pluginapi.UINode{
			ID:   "btn_download",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    "Export",
				Variant:  "primary",
				Grow:     true,
				Disabled: !canExport,
			}),
		})
	}
	actionBtns = append(actionBtns, pluginapi.UINode{
		ID:   "btn_add_queue",
		Kind: pluginapi.UINodeButton,
		Props: mustProps(pluginapi.UIButtonProps{
			Label:    "+ Queue",
			Variant:  "secondary",
			Disabled: !canExport,
		}),
	})
	if lastOut, ok := pluginapi.SafeShellPath(lastCompletedOutput(s.QueueItems)); ok {
		actionBtns = append(actionBtns, pluginapi.UINode{
			ID:   "btn_reveal_last",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:       "Reveal",
				Variant:     "secondary",
				ShellAction: pluginapi.ShellActionReveal,
				ShellPath:   lastOut,
			}),
		})
	}

	kids = append(kids, pluginapi.UINode{
		ID:   "rail_footer_actions",
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Gap:   8,
			Align: "center",
			Wrap:  true,
		}),
		Children: actionBtns,
	})

	return pluginapi.UINode{
		ID:   "rail_footer",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "ground",
			Padding:     12,
			Gap:         8,
			BorderSides: [4]int{2, 0, 0, 0},
			BorderToken: "ink",
		}),
		Children: kids,
	}
}

func lastCompletedOutput(items []queue.Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Status == queue.StatusDone && len(items[i].Outputs) > 0 {
			return items[i].Outputs[0]
		}
	}
	return ""
}

func renderAdvancedSection(s State, includePlaylistItems bool) pluginapi.UINode {
	presetOpts := make([]pluginapi.SurfaceOption, 0, len(Presets))
	for _, p := range Presets {
		presetOpts = append(presetOpts, pluginapi.SurfaceOption{
			Label: p.Label + " (" + p.Tag + ")",
			Value: p.ID,
		})
	}

	kids := []pluginapi.UINode{
		{
			ID:   "preset_select",
			Kind: pluginapi.UINodeSelect,
			Props: mustProps(pluginapi.UISelectProps{
				Label:   "Workflow Preset",
				Value:   s.ActivePreset,
				Style:   "dropdown",
				Options: presetOpts,
			}),
		},
		{
			ID:   "audio_stream",
			Kind: pluginapi.UINodeSelect,
			Props: mustProps(pluginapi.UISelectProps{
				Label:    "Audio Stream",
				Value:    s.AudioStream,
				Style:    "dropdown",
				Disabled: s.TranscriptOnly,
				Options: []pluginapi.SurfaceOption{
					{Label: "Auto (Best Audio)", Value: "bestaudio"},
					{Label: "None (Muted)", Value: "none"},
				},
			}),
		},
		{
			ID:   "filename_template",
			Kind: pluginapi.UINodeTextInput,
			Props: mustProps(pluginapi.UITextInputProps{
				Value:       s.FilenameTemplate,
				Placeholder: "Filename template (%(title)s)",
			}),
		},
	}

	if includePlaylistItems {
		kids = append(kids, pluginapi.UINode{
			ID:   "playlist_items",
			Kind: pluginapi.UINodeTextInput,
			Props: mustProps(pluginapi.UITextInputProps{
				Value:       s.PlaylistItems,
				Placeholder: "Playlist items (e.g. 1-5,7)",
			}),
		})
	}

	kids = append(kids,
		pluginapi.UINode{
			ID:   "adv_meta_row",
			Kind: pluginapi.UINodeRow,
			Props: mustProps(pluginapi.UIContainerProps{
				Wrap: true,
				Gap:  6,
			}),
			Children: []pluginapi.UINode{
				{ID: "force_keyframes", Kind: pluginapi.UINodeToggle, Props: mustProps(pluginapi.UIToggleProps{Label: "Keyframe Cuts", Checked: s.ForceKeyframesCuts, Style: "chip"})},
				{ID: "embed_thumbnail", Kind: pluginapi.UINodeToggle, Props: mustProps(pluginapi.UIToggleProps{Label: "Thumbnail", Checked: s.EmbedThumbnail, Style: "chip"})},
				{ID: "embed_chapters", Kind: pluginapi.UINodeToggle, Props: mustProps(pluginapi.UIToggleProps{Label: "Chapters", Checked: s.EmbedChapters, Style: "chip"})},
				{ID: "embed_metadata", Kind: pluginapi.UINodeToggle, Props: mustProps(pluginapi.UIToggleProps{Label: "Metadata", Checked: s.EmbedMetadata, Style: "chip"})},
			},
		},
		pluginapi.UINode{
			ID:   "cookies_browser",
			Kind: pluginapi.UINodeSelect,
			Props: mustProps(pluginapi.UISelectProps{
				Label: "Browser Cookies",
				Value: s.CookiesBrowser,
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Label: "None", Value: "none"},
					{Label: "Chrome", Value: "chrome"},
					{Label: "Firefox", Value: "firefox"},
					{Label: "Safari", Value: "safari"},
					{Label: "Edge", Value: "edge"},
					{Label: "Brave", Value: "brave"},
				},
			}),
		},
		pluginapi.UINode{
			ID:   "cookies_file",
			Kind: pluginapi.UINodeFilePicker,
			Props: mustProps(pluginapi.UIFilePickerProps{
				Label:      "Cookies File",
				Value:      s.CookiesFile,
				Extensions: []string{"txt"},
			}),
		},
		pluginapi.UINode{
			ID:   "concurrent_fragments",
			Kind: pluginapi.UINodeSelect,
			Props: mustProps(pluginapi.UISelectProps{
				Label: "Concurrent Fragments",
				Value: fmt.Sprintf("%d", s.ConcurrentFragments),
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Label: "1 (Default)", Value: "1"},
					{Label: "2x", Value: "2"},
					{Label: "4x", Value: "4"},
					{Label: "8x", Value: "8"},
				},
			}),
		},
		pluginapi.UINode{
			ID:   "parallel_downloads",
			Kind: pluginapi.UINodeSelect,
			Props: mustProps(pluginapi.UISelectProps{
				Label: "Parallel Queue Workers",
				Value: fmt.Sprintf("%d", s.ParallelDownloads),
				Style: "dropdown",
				Options: []pluginapi.SurfaceOption{
					{Label: "1 (Sequential)", Value: "1"},
					{Label: "2x", Value: "2"},
					{Label: "3x", Value: "3"},
				},
			}),
		},
		pluginapi.UINode{
			ID:   "proxy_url",
			Kind: pluginapi.UINodeTextInput,
			Props: mustProps(pluginapi.UITextInputProps{
				Value:       s.ProxyURL,
				Placeholder: "Proxy URL (http://127.0.0.1:8080)",
			}),
		},
		pluginapi.UINode{
			ID:   "rate_limit",
			Kind: pluginapi.UINodeTextInput,
			Props: mustProps(pluginapi.UITextInputProps{
				Value:       s.RateLimit,
				Placeholder: "Rate limit (e.g. 5M)",
			}),
		},
		pluginapi.UINode{
			ID:   "adv_net_toggles",
			Kind: pluginapi.UINodeRow,
			Props: mustProps(pluginapi.UIContainerProps{
				Wrap: true,
				Gap:  6,
			}),
			Children: []pluginapi.UINode{
				{ID: "auto_retry", Kind: pluginapi.UINodeToggle, Props: mustProps(pluginapi.UIToggleProps{Label: "Auto Retry", Checked: s.AutoRetry, Style: "chip"})},
				{ID: "continue_on_error", Kind: pluginapi.UINodeToggle, Props: mustProps(pluginapi.UIToggleProps{Label: "Continue on Error", Checked: s.ContinueOnError, Style: "chip"})},
			},
		},
		pluginapi.UINode{
			ID:   "btn_update_ytdlp",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    "Update yt-dlp",
				Variant:  "secondary",
				Disabled: !s.HasYTDLP || s.UpdatingYTDLP,
			}),
		},
	)
	kids = append(kids, renderCmdDisclosure(s)...)

	return pluginapi.UINode{
		ID:   "advanced_panel",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "ground",
			BorderSize:  1,
			BorderToken: "quiet",
			Padding:     10,
			Gap:         8,
		}),
		Children: kids,
	}
}

func renderQueuePanel(s State) pluginapi.UINode {
	hasRetryable := false
	hasClearable := false
	for _, it := range s.QueueItems {
		switch it.Status {
		case queue.StatusFailed:
			hasRetryable = true
		case queue.StatusCanceled:
			hasRetryable = true
			hasClearable = true
		case queue.StatusDone:
			hasClearable = true
		}
	}

	var ctrlBtns []pluginapi.UINode
	if s.QueueRunning {
		ctrlBtns = append(ctrlBtns, pluginapi.UINode{
			ID:   "btn_cancel_queue_tab",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Cancel",
				Variant: "danger",
			}),
		})
	} else if len(s.QueueItems) > 0 {
		ctrlBtns = append(ctrlBtns, pluginapi.UINode{
			ID:   "btn_start_queue",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:    "Start",
				Variant:  "primary",
				Disabled: !s.HasYTDLP,
			}),
		})
	}
	if hasRetryable {
		ctrlBtns = append(ctrlBtns, pluginapi.UINode{
			ID:   "btn_retry_failed",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Retry Failed",
				Variant: "secondary",
			}),
		})
	}
	if hasClearable {
		ctrlBtns = append(ctrlBtns, pluginapi.UINode{
			ID:   "btn_clear_done",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Clear Done",
				Variant: "ghost",
			}),
		})
	}

	var panelChildren []pluginapi.UINode
	if len(ctrlBtns) > 0 {
		panelChildren = append(panelChildren, pluginapi.UINode{
			ID:       "q_controls",
			Kind:     pluginapi.UINodeRow,
			Props:    mustProps(pluginapi.UIContainerProps{Wrap: true, Gap: 6}),
			Children: ctrlBtns,
		})
	}

	if len(s.QueueItems) == 0 {
		panelChildren = append(panelChildren, pluginapi.UINode{
			ID:   "queue_empty",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:     "No jobs queued. Click Export or + Queue below.",
				Variant:  "muted",
				FontSize: 12,
			}),
		})
		return pluginapi.UINode{
			ID:       "queue_panel",
			Kind:     pluginapi.UINodeColumn,
			Props:    mustProps(pluginapi.UIContainerProps{Gap: 10}),
			Children: panelChildren,
		}
	}

	for _, it := range s.QueueItems {
		panelChildren = append(panelChildren, renderQueueRow(it))
	}

	return pluginapi.UINode{
		ID:       "queue_panel",
		Kind:     pluginapi.UINodeColumn,
		Props:    mustProps(pluginapi.UIContainerProps{Gap: 6}),
		Children: panelChildren,
	}
}

func renderQueueRow(it queue.Item) pluginapi.UINode {
	title := it.Title
	if it.Label != "" {
		title += " · " + it.Label
	}

	topRow := pluginapi.UINode{
		ID:   "q_top_" + it.ID,
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Align:   "center",
			Justify: "between",
			Gap:     6,
		}),
		Children: []pluginapi.UINode{
			{
				ID:   "q_title_" + it.ID,
				Kind: pluginapi.UINodeText,
				Props: mustProps(pluginapi.UITextProps{
					Text:       title,
					Variant:    "body",
					SingleLine: true,
					Grow:       true,
					Tooltip:    title,
				}),
			},
			{
				ID:   "q_status_" + it.ID,
				Kind: pluginapi.UINodeText,
				Props: mustProps(pluginapi.UITextProps{
					Text:    strings.ToUpper(string(it.Status)),
					Variant: statusVariant(it.Status),
				}),
			},
		},
	}

	kids := []pluginapi.UINode{topRow}
	if it.Status == queue.StatusRunning || it.Progress > 0 {
		kids = append(kids, pluginapi.UINode{
			ID:   "q_prog_" + it.ID,
			Kind: pluginapi.UINodeProgress,
			Props: mustProps(pluginapi.UIProgressProps{
				Done:  it.Progress,
				Total: 100,
				Label: fmt.Sprintf("[%s] %s", it.PresetName, it.Message),
			}),
		})
	} else if it.Message != "" && it.Error == "" {
		kids = append(kids, pluginapi.UINode{
			ID:   "q_sub_" + it.ID,
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:        fmt.Sprintf("[%s] %s", it.PresetName, it.Message),
				Variant:     "muted",
				FontSize:    12,
				TabularNums: true,
			}),
		})
	}
	if it.Error != "" {
		kids = append(kids, pluginapi.UINode{
			ID:   "q_err_" + it.ID,
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:    it.Error,
				Variant: "danger",
			}),
		})
	}

	var actBtns []pluginapi.UINode
	if it.Status == queue.StatusDone && len(it.Outputs) > 0 {
		if safeOut, ok := pluginapi.SafeShellPath(it.Outputs[0]); ok {
			actBtns = append(actBtns, pluginapi.UINode{
				ID:   "q_reveal_" + it.ID,
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label:       "Reveal",
					Variant:     "secondary",
					Height:      28,
					ShellAction: pluginapi.ShellActionReveal,
					ShellPath:   safeOut,
				}),
			})
		}
	}
	if it.Status != queue.StatusRunning {
		actBtns = append(actBtns, pluginapi.UINode{
			ID:   "q_remove_" + it.ID,
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:   "Remove",
				Variant: "ghost",
				Height:  28,
			}),
		})
	}
	if len(actBtns) > 0 {
		kids = append(kids, pluginapi.UINode{
			ID:       "q_acts_" + it.ID,
			Kind:     pluginapi.UINodeRow,
			Props:    mustProps(pluginapi.UIContainerProps{Gap: 6, Wrap: true}),
			Children: actBtns,
		})
	}

	return pluginapi.UINode{
		ID:   "q_row_" + it.ID,
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			BorderSides: [4]int{0, 0, 1, 0},
			BorderToken: "quiet",
			PaddingV:    8,
			PaddingH:    4,
			Gap:         4,
		}),
		Children: kids,
	}
}

func statusVariant(st queue.Status) string {
	switch st {
	case queue.StatusDone:
		return "success"
	case queue.StatusFailed:
		return "danger"
	case queue.StatusRunning:
		return "accent"
	default:
		return "muted"
	}
}

func renderTimelineDeck(s State) pluginapi.UINode {
	var duration float64
	var chapters []engine.Chapter
	if s.Meta != nil {
		duration = s.Meta.Duration
		chapters = s.Meta.Chapters
	}
	playable := hasPlayableVideo(s)
	controllable := hasControllableVideo(s)
	bindVideoID := ""
	if playable {
		bindVideoID = "video_player"
	}
	playLabel, playIcon := playButtonState(s)
	clipDur := maxFloat(0, s.EndSec-s.StartSec)

	if s.DeckCollapsed {
		return pluginapi.UINode{
			ID:   "timeline_deck",
			Kind: pluginapi.UINodeRow,
			Props: mustProps(pluginapi.UIContainerProps{
				Surface:     "paper",
				BorderSides: [4]int{2, 0, 0, 0},
				BorderToken: "ink",
				PaddingH:    16,
				PaddingV:    6,
				Gap:         10,
				Align:       "center",
				Justify:     "between",
				Wrap:        true,
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "tl_collapsed_left",
					Kind: pluginapi.UINodeRow,
					Props: mustProps(pluginapi.UIContainerProps{
						Gap:         10,
						Align:       "center",
						NoFillWidth: true,
					}),
					Children: []pluginapi.UINode{
						{
							ID:   "btn_play_pause",
							Kind: pluginapi.UINodeButton,
							Props: mustProps(pluginapi.UIButtonProps{
								Label: playLabel, Icon: playIcon, Variant: "primary", Height: 28, PaddingX: 10, PaddingY: 3,
								Disabled: !controllable,
								Tooltip:  "Play / Pause / Resume (Space or K)",
							}),
						},
						{
							ID:   "tl_timecode",
							Kind: pluginapi.UINodeText,
							Props: mustProps(pluginapi.UITextProps{
								Text:          fmt.Sprintf("%s / %s", FormatTimecodePrecise(s.PlayheadSec), FormatTimecodePrecise(duration)),
								FontSize:      13,
								FontWeight:    700,
								TabularNums:   true,
								SingleLine:    true,
								BindVideoTime: bindVideoID,
								BindDuration:  duration,
							}),
						},
					},
				},
				{
					ID:   "btn_deck_toggle",
					Kind: pluginapi.UINodeButton,
					Props: mustProps(pluginapi.UIButtonProps{
						Label:    "Show Timeline",
						Icon:     "chevron-up",
						Variant:  "ghost",
						Height:   28,
						PaddingX: 10,
						PaddingY: 3,
						Tooltip:  "Show Timeline Deck",
					}),
				},
			},
		}
	}

	disabled := s.PreviewLoading || duration <= 0
	trackW := ComputeTrackWidth(s.ViewportW)
	canSaveHD := s.HasFFmpeg && s.Meta != nil && s.Meta.StreamURL != ""

	timeKids := []pluginapi.UINode{
		{
			ID:   "tl_timecode",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:          fmt.Sprintf("%s / %s", FormatTimecodePrecise(s.PlayheadSec), FormatTimecodePrecise(duration)),
				FontSize:      13,
				FontWeight:    700,
				TabularNums:   true,
				SingleLine:    true,
				BindVideoTime: bindVideoID,
				BindDuration:  duration,
			}),
		},
	}
	if s.isTrimmed() {
		timeKids = append(timeKids, pluginapi.UINode{
			ID:   "tl_clip_badge",
			Kind: pluginapi.UINodeText,
			Props: mustProps(pluginapi.UITextProps{
				Text:        "CLIP " + FormatTimestamp(clipDur),
				Variant:     "muted",
				FontSize:    12,
				TabularNums: true,
				SingleLine:  true,
			}),
		})
	}

	muteIcon := "volume"
	muteTip := "Mute (M)"
	if s.Muted {
		muteIcon = "volume-mute"
		muteTip = "Unmute (M)"
	}

	transportRow := pluginapi.UINode{
		ID:   "tl_transport_row",
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Wrap:    true,
			Gap:     8,
			Align:   "center",
			Justify: "between",
		}),
		Children: []pluginapi.UINode{
			{
				ID:       "tl_time_grp",
				Kind:     pluginapi.UINodeRow,
				Props:    mustProps(pluginapi.UIContainerProps{Gap: 8, Align: "center", NoFillWidth: true}),
				Children: timeKids,
			},
			{
				ID:   "tl_play_grp",
				Kind: pluginapi.UINodeRow,
				Props: mustProps(pluginapi.UIContainerProps{
					Gap:         4,
					Align:       "center",
					NoFillWidth: true,
				}),
				Children: []pluginapi.UINode{
					{
						ID:   "btn_skip_back",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label: "-5s", Variant: "ghost", Height: 28, PaddingX: 7, PaddingY: 3, Disabled: !controllable,
							Tooltip: "Back 5 seconds (J)",
						}),
					},
					{
						ID:   "btn_play_pause",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label: playLabel, Icon: playIcon, Variant: "primary", Height: 30, PaddingX: 12, PaddingY: 4, Disabled: !controllable,
							Tooltip: "Play / Pause / Resume (Space or K)",
						}),
					},
					{
						ID:   "btn_stop",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label: "Stop", Variant: "ghost", Height: 28, PaddingX: 8, PaddingY: 3, Disabled: !controllable,
							Tooltip: "Stop and reset to start",
						}),
					},
					{
						ID:   "btn_skip_fwd",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label: "+5s", Variant: "ghost", Height: 28, PaddingX: 7, PaddingY: 3, Disabled: !controllable,
							Tooltip: "Forward 5 seconds (L)",
						}),
					},
				},
			},
			{
				ID:   "tl_tools_grp",
				Kind: pluginapi.UINodeRow,
				Props: mustProps(pluginapi.UIContainerProps{
					Gap:         4,
					Align:       "center",
					NoFillWidth: true,
				}),
				Children: []pluginapi.UINode{
					{
						ID:   "btn_loop_toggle",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label: "Loop", Icon: "repeat", Variant: "ghost", Height: 28, PaddingX: 8, PaddingY: 3,
							Selected: s.LoopSelection, Disabled: !controllable,
							Tooltip: "Loop [IN, OUT] (Shift+L)",
						}),
					},
					{
						ID:   "btn_mute_toggle",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label: "Mute", Icon: muteIcon, IconOnly: true, Variant: "ghost", Width: 28, Height: 28,
							Selected: s.Muted, Disabled: !controllable,
							Tooltip: muteTip,
						}),
					},
					{
						ID:   "vol_slider",
						Kind: pluginapi.UINodeSlider,
						Props: mustProps(pluginapi.UISliderProps{
							Min: 0, Max: 1, Step: 0.05, Value: effectiveVolume(s), Width: 76, Disabled: !controllable,
						}),
					},
					{
						ID:   "btn_snapshot_hd",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label: "Save HD Snapshot", Icon: "camera", IconOnly: true, Variant: "ghost", Width: 28, Height: 28,
							Disabled: !canSaveHD,
							Tooltip:  "Save HD PNG snapshot at playhead (S)",
						}),
					},
					{
						ID:   "btn_fullscreen",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label: "Fullscreen", Icon: "maximize", IconOnly: true, Variant: "ghost", Width: 28, Height: 28,
							Disabled: !playable,
							Tooltip:  "Fullscreen Monitor (F)",
						}),
					},
					{
						ID:   "btn_deck_toggle",
						Kind: pluginapi.UINodeButton,
						Props: mustProps(pluginapi.UIButtonProps{
							Label: "Hide Timeline", Icon: "chevron-down", IconOnly: true, Variant: "ghost", Width: 28, Height: 28,
							Tooltip: "Hide Timeline Deck",
						}),
					},
				},
			},
		},
	}

	timelineNode := BuildTimelineNode(
		trackW,
		duration,
		s.StartSec,
		s.EndSec,
		s.PlayheadSec,
		bindVideoID,
		s.StripAsset,
		chapters,
		s.Clips,
		s.SponsorSegs,
		disabled,
	)

	midKids := []pluginapi.UINode{
		{ID: "btn_add_clip", Kind: pluginapi.UINodeButton, Props: mustProps(pluginapi.UIButtonProps{Label: "+ Clip", Variant: "secondary", Height: 28, PaddingX: 8, PaddingY: 3, Disabled: disabled})},
	}
	if len(chapters) > 0 {
		chOpts := []pluginapi.SurfaceOption{{Label: fmt.Sprintf("Chapters (%d)…", len(chapters)), Value: "none"}}
		seenLabels := map[string]bool{chOpts[0].Label: true}
		maxChapters := len(chapters)
		if maxChapters > 127 {
			maxChapters = 127
		}
		for i := 0; i < maxChapters; i++ {
			ch := chapters[i]
			lbl := fmt.Sprintf("%s · %s", FormatTimestamp(ch.StartTime), pluginapi.TruncateUTF8(ch.Title, 24))
			if seenLabels[lbl] {
				lbl = fmt.Sprintf("%s (%d)", lbl, i+1)
			}
			seenLabels[lbl] = true
			chOpts = append(chOpts, pluginapi.SurfaceOption{
				Label: lbl,
				Value: fmt.Sprintf("%d", i),
			})
		}
		midKids = append(midKids,
			pluginapi.UINode{
				ID:   "chapter_select",
				Kind: pluginapi.UINodeSelect,
				Props: mustProps(pluginapi.UISelectProps{
					Value:   nonEmptyStr(s.SelectedChapter, "none"),
					Style:   "dropdown",
					Options: chOpts,
				}),
			},
			pluginapi.UINode{
				ID:   "btn_split_chapters",
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label:    "Split Chapters",
					Variant:  "ghost",
					Height:   28,
					PaddingX: 8,
					PaddingY: 3,
					Disabled: disabled,
				}),
			},
		)
	}
	midKids = append(midKids,
		pluginapi.UINode{ID: "btn_trim_reset", Kind: pluginapi.UINodeButton, Props: mustProps(pluginapi.UIButtonProps{Label: "Reset", Variant: "ghost", Height: 28, PaddingX: 8, PaddingY: 3, Disabled: disabled})},
	)

	controlsRow := pluginapi.UINode{
		ID:   "timeline_transport",
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Wrap:    true,
			Gap:     8,
			Align:   "center",
			Justify: "between",
		}),
		Children: []pluginapi.UINode{
			{
				ID:   "tl_in_grp",
				Kind: pluginapi.UINodeRow,
				Props: mustProps(pluginapi.UIContainerProps{Gap: 4, Align: "center", NoFillWidth: true}),
				Children: []pluginapi.UINode{
					{ID: "btn_mark_in", Kind: pluginapi.UINodeButton, Props: mustProps(pluginapi.UIButtonProps{Label: "[ IN", Variant: "ghost", Height: 28, PaddingX: 7, PaddingY: 3, Disabled: disabled, Tooltip: "Set IN point at playhead (I)"})},
					{ID: "time_start_input", Kind: pluginapi.UINodeTextInput, Props: mustProps(pluginapi.UITextInputProps{Value: s.StartText, Placeholder: "00:00", Width: 68, Disabled: disabled})},
				},
			},
			{
				ID:       "tl_mid_grp",
				Kind:     pluginapi.UINodeRow,
				Props:    mustProps(pluginapi.UIContainerProps{Gap: 6, Align: "center", NoFillWidth: true, Wrap: true}),
				Children: midKids,
			},
			{
				ID:   "tl_out_grp",
				Kind: pluginapi.UINodeRow,
				Props: mustProps(pluginapi.UIContainerProps{Gap: 4, Align: "center", NoFillWidth: true}),
				Children: []pluginapi.UINode{
					{ID: "time_end_input", Kind: pluginapi.UINodeTextInput, Props: mustProps(pluginapi.UITextInputProps{Value: s.EndText, Placeholder: "00:00", Width: 68, Disabled: disabled})},
					{ID: "btn_mark_out", Kind: pluginapi.UINodeButton, Props: mustProps(pluginapi.UIButtonProps{Label: "OUT ]", Variant: "ghost", Height: 28, PaddingX: 7, PaddingY: 3, Disabled: disabled, Tooltip: "Set OUT point at playhead (O)"})},
				},
			},
		},
	}

	deckChildren := []pluginapi.UINode{transportRow, timelineNode, controlsRow}

	if len(s.Clips) > 0 {
		stripNodes := make([]pluginapi.UINode, 0, len(s.Clips)*2)
		for _, cl := range s.Clips {
			stripNodes = append(stripNodes,
				pluginapi.UINode{
					ID:   "clip_select_" + cl.ID,
					Kind: pluginapi.UINodeButton,
					Props: mustProps(pluginapi.UIButtonProps{
						Label:   fmt.Sprintf("%s (%s–%s)", pluginapi.TruncateUTF8(cl.Label, 20), FormatTimestamp(cl.Start), FormatTimestamp(cl.End)),
						Variant: "ghost",
						Height:  28,
					}),
				},
				pluginapi.UINode{
					ID:   "clip_remove_" + cl.ID,
					Kind: pluginapi.UINodeButton,
					Props: mustProps(pluginapi.UIButtonProps{
						Label:   "×",
						Variant: "ghost",
						Height:  28,
					}),
				},
			)
		}
		deckChildren = append(deckChildren, pluginapi.UINode{
			ID:       "clips_chip_row",
			Kind:     pluginapi.UINodeRow,
			Props:    mustProps(pluginapi.UIContainerProps{Wrap: true, Gap: 4}),
			Children: stripNodes,
		})
	}

	return pluginapi.UINode{
		ID:   "timeline_deck",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			Surface:     "paper",
			BorderSides: [4]int{2, 0, 0, 0},
			BorderToken: "ink",
			PaddingH:    20,
			PaddingV:    12,
			Gap:         8,
			Align:       "center",
		}),
		Children: deckChildren,
	}
}

func formatBytesHuman(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	const kb = 1024
	const mb = 1024 * kb
	const gb = 1024 * mb
	if b >= gb {
		return fmt.Sprintf("%.2f GB", float64(b)/float64(gb))
	}
	if b >= mb {
		return fmt.Sprintf("%.1f MB", float64(b)/float64(mb))
	}
	if b >= kb {
		return fmt.Sprintf("%d KB", b/kb)
	}
	return fmt.Sprintf("%d B", b)
}

func nonEmptyStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
