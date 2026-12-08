package liveui

import (
	"fmt"
	"strings"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

// RenderTree builds the simplified Studio Bauhaus × Sage Garden Live UITree for the current State.
func RenderTree(s State) pluginapi.UITree {
	rootChildren := make([]pluginapi.UINode, 0, 6)

	// 1. Top Studio Bar
	rootChildren = append(rootChildren, renderTopBar(s))

	// 2. Helper Need Banners (async in-plugin downloads + Auto-Detect)
	if !s.HasYTDLP || s.YTDLPDownloading {
		rootChildren = append(rootChildren, renderNeedBanner(
			"need_ytdlp",
			"yt-dlp engine is not installed yet.",
			"Download yt-dlp",
			"btn_detect_ytdlp",
			s.DetectingTarget == "yt-dlp",
			s.DetectingTarget != "",
			s.YTDLPDownloading,
			s.YTDLPDownloadPct,
			s.YTDLPDownloadMsg,
			"btn_cancel_ytdlp_dl",
		))
	}
	if !s.HasFFmpeg || s.FFmpegDownloading {
		rootChildren = append(rootChildren, renderNeedBanner(
			"need_ffmpeg",
			"FFmpeg not found — needed for merging HD streams, clipping, GIFs, and HD snapshots.",
			"Download FFmpeg",
			"btn_detect_ffmpeg",
			s.DetectingTarget == "ffmpeg",
			s.DetectingTarget != "",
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

	// 5. Overlays (workspace-scoped blocking load modal, binary picker, or fullscreen video monitor)
	if s.PreviewLoading {
		rootChildren = append(rootChildren, renderLoadingModal(s))
	} else if s.DetectModalOpen && len(s.DetectCandidates) > 0 {
		rootChildren = append(rootChildren, renderDetectBinaryDialog(s))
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

func renderNeedBanner(id, msg, btnLabel, detectBtnID string, detectingThis, detectingAny, downloading bool, pct float64, dlMsg, cancelID string) pluginapi.UINode {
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
		detectLabel := "Auto-Detect"
		if detectingThis {
			detectLabel = "Scanning…"
		}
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
				ID:   detectBtnID,
				Kind: pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{
					Label:    detectLabel,
					Variant:  "secondary",
					Disabled: detectingAny,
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
	availW := max(260, s.ViewportW-railW-40)
	if stacked {
		availW = max(240, s.ViewportW-44)
	}
	return availW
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

func renderDetectBinaryDialog(s State) pluginapi.UINode {
	targetName := "yt-dlp"
	if s.DetectModalTarget == "ffmpeg" {
		targetName = "FFmpeg"
	}
	opts := make([]pluginapi.BinaryPickerOption, 0, len(s.DetectCandidates))
	for _, cand := range s.DetectCandidates {
		src := cand.Source.Label()
		lbl := targetName + " — " + src
		if cand.Version != "" {
			lbl = fmt.Sprintf("%s %s — %s", targetName, cand.Version, src)
		}
		opts = append(opts, pluginapi.BinaryPickerOption{
			Label:   lbl,
			Path:    cand.Path,
			Source:  src,
			Version: cand.Version,
		})
	}
	return pluginapi.BuildBinaryPickerDialog(pluginapi.BinaryPickerDialogProps{
		DialogID:    "detect_binary_dialog",
		SelectID:    "detect_binary_select",
		CancelID:    "btn_detect_cancel",
		ApplyID:     "btn_detect_apply",
		Title:       fmt.Sprintf("Select %s Binary", targetName),
		Subtitle:    "Found multiple installations. Choose which binary to use.",
		SelectLabel: "Detected Installations",
		PathLabel:   "Full Path",
		CancelLabel: "Cancel",
		ApplyLabel:  "Use Selected",
		Open:        s.DetectModalOpen,
		SelectedIdx: s.DetectSelectedIdx,
		Options:     opts,
	})
}
