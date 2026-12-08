package liveui

import (
	"fmt"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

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
	clipDur := max(0.0, s.EndSec-s.StartSec)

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
				ID:    "tl_in_grp",
				Kind:  pluginapi.UINodeRow,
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
				ID:    "tl_out_grp",
				Kind:  pluginapi.UINodeRow,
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
