package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

const defaultSponsorBlockAPI = "https://sponsor.ajay.app/api/skipSegments"

// SponsorSegment represents a single SponsorBlock skip/highlight interval.
type SponsorSegment struct {
	Category string
	Start    float64
	End      float64
}

// FetchSponsorBlockSegments fetches SponsorBlock segments for an 11-char YouTube video ID.
// Only called when the user has enabled SponsorBlock; sends only videoID and categories.
func FetchSponsorBlockSegments(ctx context.Context, client *http.Client, endpoint, videoID string, categories []string, duration float64) ([]SponsorSegment, error) {
	if len(videoID) != 11 {
		return nil, nil
	}
	if client == nil {
		client = previewHTTP
	}
	if strings.TrimSpace(endpoint) == "" {
		endpoint = defaultSponsorBlockAPI
	}
	if len(categories) == 0 {
		categories = []string{"sponsor"}
	}

	catsJSON, err := json.Marshal(categories)
	if err != nil {
		return nil, err
	}
	reqURL := fmt.Sprintf("%s?videoID=%s&categories=%s", endpoint, url.QueryEscape(videoID), url.QueryEscape(string(catsJSON)))

	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	log := pluginapi.LoggerFromContext(ctx).With("component", "preview")
	log.Debug("fetching sponsorblock segments", "video_id", videoID, "categories", len(categories))

	req, err := http.NewRequestWithContext(tctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Warn("sponsorblock request failed", "err", pluginapi.RedactString(err.Error()))
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		log.Debug("sponsorblock no segments found", "video_id", videoID)
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		log.Warn("sponsorblock unexpected HTTP status", "status", resp.StatusCode)
		return nil, fmt.Errorf("sponsorblock HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}

	var raw []struct {
		Category string     `json:"category"`
		Segment  [2]float64 `json:"segment"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}

	out := make([]SponsorSegment, 0, len(raw))
	for _, r := range raw {
		start, end := r.Segment[0], r.Segment[1]
		if start < 0 {
			start = 0
		}
		if duration > 0 && end > duration {
			end = duration
		}
		if end <= start {
			continue
		}
		out = append(out, SponsorSegment{
			Category: r.Category,
			Start:    start,
			End:      end,
		})
	}
	return out, nil
}
