package liveui

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/preview"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	TimelineHeight = 52
	HandleWidth    = 10
	MinClipSeconds = 1.0
)

type ClipSegment struct {
	ID    string
	Label string
	Start float64
	End   float64
}

// ComputeTrackWidth calculates a responsive full-width timeline width from the workspace viewport.
func ComputeTrackWidth(viewportW int) int {
	w := viewportW - 44
	if w < 220 {
		return 220
	}
	if w > 1500 {
		return 1500
	}
	return w
}

// TimeToX maps a timestamp in seconds to a pixel X coordinate within [0..trackW].
func TimeToX(sec, duration float64, trackW int) float64 {
	if duration <= 0 || trackW <= 0 {
		return 0
	}
	if sec < 0 {
		sec = 0
	}
	if sec > duration {
		sec = duration
	}
	return (sec / duration) * float64(trackW)
}

// XToTime maps a pixel X coordinate within [0..trackW] to seconds within [0..duration].
func XToTime(x, duration float64, trackW int) float64 {
	if duration <= 0 || trackW <= 0 {
		return 0
	}
	if x < 0 {
		x = 0
	}
	if x > float64(trackW) {
		x = float64(trackW)
	}
	return (x / float64(trackW)) * duration
}

// FormatTimestamp formats seconds as HH:MM:SS (or MM:SS when under 1 hour).
func FormatTimestamp(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	total := int(math.Round(sec))
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// FormatTimecodePrecise formats seconds with tenth-of-a-second precision (MM:SS.d).
func FormatTimecodePrecise(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	tenths := int(math.Round(sec*10)) % 10
	total := int(math.Floor(sec))
	if tenths == 0 && math.Round(sec*10) > float64(total*10) {
		total = int(math.Round(sec))
		tenths = 0
	}
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d.%d", h, m, s, tenths)
	}
	return fmt.Sprintf("%02d:%02d.%d", m, s, tenths)
}

// ParseTimestamp parses SS, MM:SS, or HH:MM:SS into seconds.
func ParseTimestamp(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	parts := strings.Split(s, ":")
	if len(parts) > 3 {
		return 0, false
	}
	var total float64
	for _, p := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		total = total*60 + v
	}
	return total, true
}

// ApplyHandleDrag updates startSec or endSec from a trim_start / trim_end drag_end X position.
func ApplyHandleDrag(which string, xPx float64, startSec, endSec, duration float64, trackW int) (float64, float64) {
	if duration <= 0 {
		return startSec, endSec
	}
	minClip := math.Min(MinClipSeconds, duration)
	switch which {
	case "trim_start":
		t := XToTime(xPx+float64(HandleWidth)/2, duration, trackW)
		if t > endSec-minClip {
			t = endSec - minClip
		}
		if t < 0 {
			t = 0
		}
		return t, endSec
	case "trim_end":
		t := XToTime(xPx+float64(HandleWidth)/2, duration, trackW)
		if t < startSec+minClip {
			t = startSec + minClip
		}
		if t > duration {
			t = duration
		}
		return startSec, t
	default:
		return startSec, endSec
	}
}

// ApplyWindowDrag shifts both startSec and endSec while preserving clip length.
func ApplyWindowDrag(xPx float64, startSec, endSec, duration float64, trackW int) (float64, float64) {
	if duration <= 0 {
		return startSec, endSec
	}
	span := endSec - startSec
	if span < 0 {
		span = 0
	}
	newStart := XToTime(xPx, duration, trackW)
	if newStart < 0 {
		newStart = 0
	}
	if newStart+span > duration {
		newStart = duration - span
	}
	if newStart < 0 {
		newStart = 0
	}
	return newStart, newStart + span
}

// BuildTimelineNode constructs the FFmpeg-Studio-grade interactive filmstrip Stack.
func BuildTimelineNode(
	trackW int,
	duration float64,
	startSec, endSec, playheadSec float64,
	bindVideoID string,
	stripAsset string,
	chapters []engine.Chapter,
	clips []ClipSegment,
	sponsorSegs []preview.SponsorSegment,
	disabled bool,
) pluginapi.UINode {
	if trackW < 220 {
		trackW = 220
	}
	var startX, endX float64
	if duration <= 0 {
		startX = 0
		endX = float64(trackW)
	} else {
		startX = TimeToX(startSec, duration, trackW)
		endX = TimeToX(endSec, duration, trackW)
		if endX < startX+float64(HandleWidth) {
			endX = math.Min(float64(trackW), startX+float64(HandleWidth))
		}
	}

	ops := make([]pluginapi.UICanvasOp, 0, 16+len(chapters)+len(clips)+len(sponsorSegs))
	if stripAsset != "" {
		ops = append(ops, pluginapi.UICanvasOp{
			Kind: "image",
			Src:  "asset:" + stripAsset,
			Fit:  "fill",
			X:    0,
			Y:    0,
			W:    float64(trackW),
			H:    TimelineHeight,
		})
	} else {
		ops = append(ops, pluginapi.UICanvasOp{
			Kind:  "rect",
			Token: "field_support",
			X:     0,
			Y:     0,
			W:     float64(trackW),
			H:     TimelineHeight,
		})
	}

	// Queued clips overlay (top strip).
	for _, cl := range clips {
		cx1 := TimeToX(cl.Start, duration, trackW)
		cx2 := TimeToX(cl.End, duration, trackW)
		if cx2 > cx1+2 {
			ops = append(ops, pluginapi.UICanvasOp{
				Kind:  "rect",
				Token: "blue_ink",
				X:     cx1,
				Y:     0,
				W:     cx2 - cx1,
				H:     5,
			})
		}
	}

	// SponsorBlock overlay (bottom warning/danger strip).
	for _, sb := range sponsorSegs {
		sx1 := TimeToX(sb.Start, duration, trackW)
		sx2 := TimeToX(sb.End, duration, trackW)
		if sx2 > sx1+2 {
			tok := "warning"
			if sb.Category == "sponsor" {
				tok = "danger"
			}
			ops = append(ops, pluginapi.UICanvasOp{
				Kind:  "rect",
				Token: tok,
				X:     sx1,
				Y:     TimelineHeight - 6,
				W:     sx2 - sx1,
				H:     6,
			})
		}
	}

	// Chapter tick marks.
	for _, ch := range chapters {
		if ch.StartTime <= 0 || ch.StartTime >= duration {
			continue
		}
		cx := TimeToX(ch.StartTime, duration, trackW)
		ops = append(ops, pluginapi.UICanvasOp{
			Kind:  "rect",
			Token: "paper",
			X:     math.Max(0, cx-1),
			Y:     3,
			W:     2,
			H:     TimelineHeight - 6,
		})
	}

	// Translucent scrim outside active selection so filmstrip remains visible.
	if startX > 1 {
		ops = append(ops, pluginapi.UICanvasOp{
			Kind:  "rect",
			Token: "scrim",
			X:     0,
			Y:     0,
			W:     startX,
			H:     TimelineHeight,
		})
	}
	if endX < float64(trackW)-1 {
		ops = append(ops, pluginapi.UICanvasOp{
			Kind:  "rect",
			Token: "scrim",
			X:     endX,
			Y:     0,
			W:     float64(trackW) - endX,
			H:     TimelineHeight,
		})
	}

	// Active trim selection top & bottom accent rails.
	selW := math.Max(endX-startX, 4)
	ops = append(ops,
		pluginapi.UICanvasOp{Kind: "rect", Token: "accent", X: startX, Y: 0, W: selW, H: 3},
		pluginapi.UICanvasOp{Kind: "rect", Token: "accent", X: startX, Y: TimelineHeight - 3, W: selW, H: 3},
	)

	// Unbound playhead (e.g. WebView mode where BindVideo is empty): draw static/throttled playhead.
	if bindVideoID == "" && duration > 0 && !disabled {
		px := TimeToX(playheadSec, duration, trackW)
		if px < 0 {
			px = 0
		} else if px > float64(trackW) {
			px = float64(trackW)
		}
		capX := math.Min(math.Max(px-6, 0), float64(trackW)-12)
		barX := math.Min(math.Max(px-2, 0), float64(trackW)-4)
		ops = append(ops,
			pluginapi.UICanvasOp{Kind: "rect", Token: "paper", X: capX, Y: 0, W: 12, H: 5},
			pluginapi.UICanvasOp{Kind: "rect", Token: "danger", X: barX, Y: 0, W: 4, H: TimelineHeight},
		)
	}

	leftHandleX := math.Min(math.Max(startX-float64(HandleWidth)/2, 0), float64(trackW-HandleWidth))
	rightHandleX := math.Min(math.Max(endX-float64(HandleWidth)/2, 0), float64(trackW-HandleWidth))

	var bindMin, bindMax float64
	if duration > 0 && endSec > startSec {
		bindMin = startSec
		bindMax = endSec
	}

	stackChildren := []pluginapi.UINode{
		{
			ID:   "trim_canvas",
			Kind: pluginapi.UINodeCanvas,
			Props: mustProps(pluginapi.UICanvasProps{
				Width:         trackW,
				Height:        TimelineHeight,
				Surface:       "ground",
				BorderWidth:   0,
				Clickable:     !disabled && duration > 0,
				BindVideo:     bindVideoID,
				BindDuration:  duration,
				BindPos:       playheadSec,
				BindMin:       bindMin,
				BindMax:       bindMax,
				PlayheadWidth: 4,
				Ops:           ops,
			}),
		},
	}

	isTrimmed := !disabled && duration > 0 && (startSec > 0.05 || endSec < duration-0.05)
	if isTrimmed && endX-startX > float64(HandleWidth*2+12) {
		winX := startX + float64(HandleWidth)/2
		winW := int(endX - startX - float64(HandleWidth))
		stackChildren = append(stackChildren, pluginapi.UINode{
			ID:   "trim_window",
			Kind: pluginapi.UINodeDraggable,
			Props: mustProps(pluginapi.UIDraggableProps{
				X:         winX,
				Y:         0,
				Width:     winW,
				Height:    10,
				BoundW:    trackW,
				BoundH:    TimelineHeight,
				Resizable: false,
				Disabled:  false,
			}),
		})
	}

	stackChildren = append(stackChildren,
		pluginapi.UINode{
			ID:   "trim_start",
			Kind: pluginapi.UINodeDraggable,
			Props: mustProps(pluginapi.UIDraggableProps{
				X:         leftHandleX,
				Y:         0,
				Width:     HandleWidth,
				Height:    TimelineHeight,
				BoundW:    trackW,
				BoundH:    TimelineHeight,
				Resizable: false,
				Disabled:  disabled || duration <= 0,
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "trim_start_bar",
					Kind: pluginapi.UINodeColumn,
					Props: mustProps(pluginapi.UIContainerProps{
						Width:   HandleWidth,
						Height:  TimelineHeight,
						Surface: "accent",
					}),
				},
			},
		},
		pluginapi.UINode{
			ID:   "trim_end",
			Kind: pluginapi.UINodeDraggable,
			Props: mustProps(pluginapi.UIDraggableProps{
				X:         rightHandleX,
				Y:         0,
				Width:     HandleWidth,
				Height:    TimelineHeight,
				BoundW:    trackW,
				BoundH:    TimelineHeight,
				Resizable: false,
				Disabled:  disabled || duration <= 0,
			}),
			Children: []pluginapi.UINode{
				{
					ID:   "trim_end_bar",
					Kind: pluginapi.UINodeColumn,
					Props: mustProps(pluginapi.UIContainerProps{
						Width:   HandleWidth,
						Height:  TimelineHeight,
						Surface: "accent",
					}),
				},
			},
		},
	)

	stack := pluginapi.UINode{
		ID:   "trim_stack",
		Kind: pluginapi.UINodeStack,
		Props: mustProps(pluginapi.UIContainerProps{
			Width:  trackW,
			Height: TimelineHeight,
		}),
		Children: stackChildren,
	}

	return pluginapi.UINode{
		ID:   "trim_frame",
		Kind: pluginapi.UINodeColumn,
		Props: mustProps(pluginapi.UIContainerProps{
			NoFillWidth: true,
			BorderSize:  2,
			BorderToken: "ink",
			Padding:     0,
		}),
		Children: []pluginapi.UINode{stack},
	}
}

func mustProps(v any) map[string]json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]json.RawMessage
	_ = json.Unmarshal(raw, &out)
	return out
}
