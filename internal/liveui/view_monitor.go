package liveui

import (
	"fmt"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

func renderMonitorStage(s State) pluginapi.UINode {
	stacked := s.ViewportW > 0 && s.ViewportW < 680
	availW := stageAvailWidth(s, stacked)
	cardW := min(480, availW)

	if s.Meta == nil {
		emptyW := min(440, availW)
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
			Children: []pluginapi.UINode{renderPlaylistMonitorCard(s, min(500, availW))},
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
			vidH := min(360, max(220, (s.ViewportW*9)/16))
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
		thumbW := min(360, cardW-32)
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
		tw := max(220, w-32)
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
		tw := max(220, w-32)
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
		tw := max(220, w-32)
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
				ID:    "fs_mark_in",
				Kind:  pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{Label: "[ IN", Variant: "ghost", Tooltip: "Set IN point (I)"}),
			},
			{
				ID:    "fs_mark_out",
				Kind:  pluginapi.UINodeButton,
				Props: mustProps(pluginapi.UIButtonProps{Label: "OUT ]", Variant: "ghost", Tooltip: "Set OUT point (O)"}),
			},
			{
				ID:    "fs_loop_toggle",
				Kind:  pluginapi.UINodeButton,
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
