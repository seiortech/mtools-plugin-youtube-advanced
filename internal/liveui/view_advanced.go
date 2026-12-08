package liveui

import (
	"fmt"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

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
		pluginapi.UINode{
			ID:   "engine_detect_row",
			Kind: pluginapi.UINodeRow,
			Props: mustProps(pluginapi.UIContainerProps{
				Wrap: true,
				Gap:  6,
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "btn_detect_ytdlp_settings",
					Kind: pluginapi.UINodeButton,
					Props: mustProps(pluginapi.UIButtonProps{
						Label:    nonEmptyStr(detectBtnLabel("Auto-Detect yt-dlp", s.DetectingTarget == "yt-dlp"), "Auto-Detect yt-dlp"),
						Variant:  "secondary",
						Disabled: s.DetectingTarget != "",
					}),
				},
				{
					ID:   "btn_detect_ffmpeg_settings",
					Kind: pluginapi.UINodeButton,
					Props: mustProps(pluginapi.UIButtonProps{
						Label:    nonEmptyStr(detectBtnLabel("Auto-Detect FFmpeg", s.DetectingTarget == "ffmpeg"), "Auto-Detect FFmpeg"),
						Variant:  "secondary",
						Disabled: s.DetectingTarget != "",
					}),
				},
			},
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

func detectBtnLabel(base string, scanning bool) string {
	if scanning {
		return "Scanning…"
	}
	return base
}
