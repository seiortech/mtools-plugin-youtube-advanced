package liveui

import (
	"fmt"
	"strings"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/queue"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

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
	if activeTab != "queue" && activeTab != "history" {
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
				{Label: fmt.Sprintf("History (%d)", len(s.History)), Value: "history"},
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

	switch activeTab {
	case "queue":
		scrollChildren = append(scrollChildren, renderQueuePanel(s))
	case "history":
		scrollChildren = append(scrollChildren, renderHistoryPanel(s))
	default:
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

	dirRowKids := []pluginapi.UINode{
		{
			ID:   "output_dir_picker",
			Kind: pluginapi.UINodeDirPicker,
			Props: mustProps(pluginapi.UIDirPickerProps{
				Label: "Output Folder",
				Value: s.OutputDir,
			}),
		},
	}
	if safeDir, ok := pluginapi.SafeShellPath(s.OutputDir); ok {
		dirRowKids = append(dirRowKids, pluginapi.UINode{
			ID:   "btn_open_out_dir",
			Kind: pluginapi.UINodeButton,
			Props: mustProps(pluginapi.UIButtonProps{
				Label:       "Open Folder",
				Variant:     "secondary",
				Height:      32,
				ShellAction: pluginapi.ShellActionOpenFolder,
				ShellPath:   safeDir,
			}),
		})
	}
	kids = append(kids, pluginapi.UINode{
		ID:   "output_dir_row",
		Kind: pluginapi.UINodeRow,
		Props: mustProps(pluginapi.UIContainerProps{
			Gap:   8,
			Align: "end",
		}),
		Children: dirRowKids,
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
	if lastOut, ok := pluginapi.SafeShellPath(lastRevealOutput(s)); ok {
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

func lastRevealOutput(s State) string {
	if p := lastCompletedOutput(s.QueueItems); p != "" {
		return p
	}
	if s.LastSnapshotPath != "" {
		return s.LastSnapshotPath
	}
	for _, h := range s.History {
		if h.OutputFile != "" {
			return h.OutputFile
		}
		if len(h.Outputs) > 0 && h.Outputs[0] != "" {
			return h.Outputs[0]
		}
	}
	return ""
}

func renderHistoryPanel(s State) pluginapi.UINode {
	items := make([]pluginapi.UIHistoryItem, 0, len(s.History))
	for _, e := range s.History {
		revealPath := e.OutputFile
		if revealPath == "" && len(e.Outputs) > 0 {
			revealPath = e.Outputs[0]
		}
		if revealPath == "" {
			revealPath = e.OutputDir
		}
		items = append(items, pluginapi.UIHistoryItem{
			ID:         e.ID,
			Title:      e.Title,
			Subtitle:   e.Summary,
			Timestamp:  e.CompletedAt.Local().Format("2006-01-02 15:04"),
			RevealPath: revealPath,
			CanDelete:  true,
		})
	}
	return pluginapi.BuildHistorySection(pluginapi.UIHistorySectionProps{
		IDPrefix:    "hist",
		Title:       "Download History",
		EmptyTitle:  "No downloads yet",
		EmptyBody:   "Completed media, clips, and snapshots will appear here.",
		ShowLabel:   "Show",
		ClearLabel:  "Clear All",
		DeleteLabel: "×",
		Items:       items,
	})
}
