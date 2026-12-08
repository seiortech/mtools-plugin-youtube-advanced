package liveui

import (
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func renderEmbedErrorCard(s State, stacked bool) pluginapi.UINode {
	availW := stageAvailWidth(s, stacked)
	cardW := min(480, availW)
	kids := make([]pluginapi.UINode, 0, 4)
	if s.ThumbAsset != "" {
		tw := max(220, cardW-32)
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
		wvProps.Height = min(360, max(220, (s.ViewportW*9)/16))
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
