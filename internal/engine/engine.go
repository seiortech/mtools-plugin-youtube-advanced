package engine

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	ytDlpBaseURL      = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/"
	ffbinariesBaseURL = "https://github.com/ffbinaries/ffbinaries-prebuilt/releases/download/v6.1/"
	maxMetaScanBytes  = 16 * 1024 * 1024
	maxDownloadBytes  = 256 * 1024 * 1024
)

var httpClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&http.Transport{}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	},
}

var (
	ErrMissingBinary       = errors.New("yt-dlp executable is missing")
	ErrMissingFFmpeg       = errors.New("ffmpeg executable is missing")
	ErrInvalidURL          = errors.New("enter a valid http or https media URL")
	ErrInvalidTimeRange    = errors.New("invalid time-range format; use HH:MM:SS or MM:SS")
	ErrInvalidProxyURL     = errors.New("invalid proxy URL; use http://, https://, or socks5://")
	ErrInvalidCookiesFile    = errors.New("cookies file does not exist or cannot be read")
	ErrInvalidCookiesBrowser = errors.New("unsupported browser for cookies")
	ErrInvalidOption         = errors.New("invalid option value: control characters or leading dash not allowed")
	ErrInvalidRateLimit      = errors.New("invalid rate limit; use e.g. 5M or 500K")
	ErrUnsupportedPlatform   = errors.New("unsupported platform for automatic binary download")
	ErrTranscriptFailed      = errors.New("failed to clean transcript file")
	ErrGIFExportFailed       = errors.New("failed to export animated GIF")
)

type FormatInfo struct {
	FormatID       string            `json:"format_id"`
	Ext            string            `json:"ext"`
	Resolution     string            `json:"resolution"`
	Width          int               `json:"width"`
	Height         int               `json:"height"`
	FPS            float64           `json:"fps"`
	VCodec         string            `json:"vcodec"`
	ACodec         string            `json:"acodec"`
	FormatNote     string            `json:"format_note"`
	Protocol       string            `json:"protocol"`
	Filesize       int64             `json:"filesize"`
	FilesizeApprox int64             `json:"filesize_approx"`
	TBR            float64           `json:"tbr"`
	URL            string            `json:"url"`
	HTTPHeaders    map[string]string `json:"http_headers"`
}

type Chapter struct {
	Title     string  `json:"title"`
	StartTime float64 `json:"start_time"`
	EndTime   float64 `json:"end_time"`
}

type StoryboardFragment struct {
	URL      string  `json:"url"`
	Duration float64 `json:"duration"`
}

type StoryboardSpec struct {
	Width       int                  `json:"width"`
	Height      int                  `json:"height"`
	Rows        int                  `json:"rows"`
	Columns     int                  `json:"columns"`
	FPS         float64              `json:"fps"`
	Fragments   []StoryboardFragment `json:"fragments"`
	HTTPHeaders map[string]string    `json:"http_headers,omitempty"`
}

type SubtitleLang struct {
	Code string
	Name string
	Auto bool
}

type VideoMetadata struct {
	ID             string
	Title          string
	Uploader       string
	Duration       float64
	DurationString string
	Thumbnail      string
	WebpageURL     string
	IsPlaylist     bool
	PlaylistCount  int
	Formats        []FormatInfo
	Chapters       []Chapter
	Storyboard      *StoryboardSpec
	SubtitleLangs   []SubtitleLang
	StreamURL       string
	HTTPHeaders     map[string]string
	PlayableURL          string
	PlayableHeaders      map[string]string
	PlayableExt          string
	PlayableAudioURL     string
	PlayableAudioHeaders map[string]string
	PlayableWidth        int
	PlayableHeight       int
	PlayableBandwidth    int
}

type MetadataOptions struct {
	CookiesBrowser string
	CookiesFile    string
	ProxyURL       string
}

type CommandOptions struct {
	URL                 string
	OutputDir           string
	FFmpegPath          string
	PlaylistItems       string
	VideoStream         string
	AudioStream         string
	OutputFormat        string
	AudioQuality        string
	FilenameTemplate    string
	TimeStart           string
	TimeEnd             string
	ForceKeyframesCuts  bool
	SponsorBlockMode    string
	SponsorBlockCats    string
	EmbedSubtitles      bool
	WriteAutoSubs       bool
	SubLangs            string
	TranscriptOnly      bool
	SubFormat           string
	EmbedThumbnail      bool
	EmbedChapters       bool
	EmbedMetadata       bool
	CookiesBrowser      string
	CookiesFile         string
	ConcurrentFragments int
	ProxyURL            string
	RateLimit           string
	ContinueOnError     bool
}

// ParseURL validates and trims an http(s) URL while blocking yt-dlp flag injection.
func ParseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrInvalidURL
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", ErrInvalidURL
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", ErrInvalidURL
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return "", ErrInvalidURL
	}
	return trimmed, nil
}

// ExtractYouTubeVideoID returns the 11-character YouTube video ID if the URL is a YouTube watch/short/embed link.
func ExtractYouTubeVideoID(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Host)
	switch {
	case strings.Contains(host, "youtu.be"):
		id := strings.Trim(u.Path, "/")
		if len(id) == 11 {
			return id
		}
	case strings.Contains(host, "youtube.com"):
		if v := u.Query().Get("v"); len(v) == 11 {
			return v
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live") && len(parts[1]) == 11 {
			return parts[1]
		}
	}
	return ""
}

// ParseRateLimit validates a yt-dlp rate limit string (e.g. 5M, 500K, 1.5G).
func ParseRateLimit(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	last := s[len(s)-1]
	numPart := s
	if (last >= 'A' && last <= 'Z') || (last >= 'a' && last <= 'z') {
		switch strings.ToUpper(string(last)) {
		case "K", "M", "G":
			numPart = s[:len(s)-1]
		default:
			return "", ErrInvalidRateLimit
		}
	}
	val, err := strconv.ParseFloat(numPart, 64)
	if err != nil || val <= 0 {
		return "", ErrInvalidRateLimit
	}
	return s, nil
}

// ParseProgressLine parses yt-dlp "[download]  42.3% of 10.50MiB at 2.15MiB/s ETA 00:03" lines without regex allocations.
func ParseProgressLine(line string) (percent float64, detail string, ok bool) {
	idx := strings.Index(line, "[download]")
	if idx < 0 {
		return 0, "", false
	}
	rest := strings.TrimSpace(line[idx+len("[download]"):])
	pctIdx := strings.IndexByte(rest, '%')
	if pctIdx <= 0 {
		return 0, "", false
	}
	pctStr := strings.TrimSpace(rest[:pctIdx])
	pct, err := strconv.ParseFloat(pctStr, 64)
	if err != nil || pct < 0 || pct > 100 {
		return 0, "", false
	}
	tail := strings.TrimSpace(rest[pctIdx+1:])
	tail = strings.TrimPrefix(tail, "of ")
	return pct, tail, true
}

func BuildArgs(opts CommandOptions) ([]string, error) {
	cleanURL, err := ParseURL(opts.URL)
	if err != nil {
		return nil, err
	}

	args := []string{
		"--newline",
		"--no-colors",
		"--continue",
		"--retries", "10",
		"--fragment-retries", "10",
		"--retry-sleep", "exp=1:30",
		"--file-access-retries", "3",
		"--socket-timeout", "30",
	}

	if opts.ContinueOnError {
		args = append(args, "--ignore-errors")
	}

	if ff := strings.TrimSpace(opts.FFmpegPath); ff != "" {
		args = append(args, "--ffmpeg-location", ff)
	}

	if tpl := strings.TrimSpace(opts.FilenameTemplate); tpl != "" {
		if err := validateSafeArgValue(tpl); err != nil {
			return nil, fmt.Errorf("%w: filename template", err)
		}
		args = append(args, "-o", tpl+".%(ext)s")
	} else {
		args = append(args, "-o", "%(title)s.%(ext)s")
	}

	if pi := strings.TrimSpace(opts.PlaylistItems); pi != "" {
		if err := validateSafeArgValue(pi); err != nil {
			return nil, fmt.Errorf("%w: playlist items", err)
		}
		args = append(args, "--playlist-items", pi)
	}

	// Transcript-only mode skips media download entirely.
	if opts.TranscriptOnly {
		args = append(args, "--skip-download", "--write-subs")
		if opts.WriteAutoSubs {
			args = append(args, "--write-auto-subs")
		}
		langs := strings.TrimSpace(opts.SubLangs)
		if langs == "" {
			langs = "en"
		}
		if err := validateSafeArgValue(langs); err != nil {
			return nil, fmt.Errorf("%w: subtitle languages", err)
		}
		args = append(args, "--sub-langs", langs)
		subFmt := strings.TrimSpace(opts.SubFormat)
		if subFmt == "" || subFmt == "txt" {
			subFmt = "vtt"
		}
		args = append(args, "--sub-format", subFmt)
	} else {
		audioOnlyOut := isAudioOnlyFormat(opts.OutputFormat)
		vs := strings.TrimSpace(opts.VideoStream)
		as := strings.TrimSpace(opts.AudioStream)

		if audioOnlyOut || vs == "none" {
			if as == "none" {
				as = "bestaudio"
			}
			if as != "" {
				args = append(args, "-f", as)
			} else {
				args = append(args, "-f", "bestaudio/best")
			}
			args = append(args, "-x")
			if audioOnlyOut {
				args = append(args, "--audio-format", opts.OutputFormat)
			}
			if aq := strings.TrimSpace(opts.AudioQuality); aq != "" {
				args = append(args, "--audio-quality", aq)
			}
		} else {
			fmtSelector := buildVideoAudioSelector(vs, as)
			if fmtSelector != "" {
				args = append(args, "-f", fmtSelector)
			}
			if outFmt := strings.TrimSpace(opts.OutputFormat); outFmt != "" && outFmt != "auto" && outFmt != "gif" {
				args = append(args, "--merge-output-format", outFmt)
			} else if opts.OutputFormat == "gif" {
				args = append(args, "--merge-output-format", "mp4")
			}
		}

		ts := strings.TrimSpace(opts.TimeStart)
		te := strings.TrimSpace(opts.TimeEnd)
		if ts != "" || te != "" {
			if ts != "" && !validTimestampArg(ts) {
				return nil, ErrInvalidTimeRange
			}
			if te != "" && !validTimestampArg(te) {
				return nil, ErrInvalidTimeRange
			}
			if ts == "" {
				ts = "0"
			}
			if te == "" {
				te = "inf"
			}
			args = append(args, "--download-sections", fmt.Sprintf("*%s-%s", ts, te))
			if opts.ForceKeyframesCuts {
				args = append(args, "--force-keyframes-at-cuts")
			}
		}

		switch strings.TrimSpace(opts.SponsorBlockMode) {
		case "remove":
			cats := strings.TrimSpace(opts.SponsorBlockCats)
			if cats == "" {
				cats = "sponsor"
			}
			if err := validateSafeArgValue(cats); err != nil {
				return nil, fmt.Errorf("%w: sponsorblock categories", err)
			}
			args = append(args, "--sponsorblock-remove", cats)
		case "mark":
			cats := strings.TrimSpace(opts.SponsorBlockCats)
			if cats == "" {
				cats = "all"
			}
			if err := validateSafeArgValue(cats); err != nil {
				return nil, fmt.Errorf("%w: sponsorblock categories", err)
			}
			args = append(args, "--sponsorblock-mark", cats)
		}

		if opts.EmbedSubtitles {
			args = append(args, "--write-subs", "--embed-subs")
			if opts.WriteAutoSubs {
				args = append(args, "--write-auto-subs")
			}
			if langs := strings.TrimSpace(opts.SubLangs); langs != "" {
				if err := validateSafeArgValue(langs); err != nil {
					return nil, fmt.Errorf("%w: subtitle languages", err)
				}
				args = append(args, "--sub-langs", langs)
			}
		}
		if opts.EmbedThumbnail {
			args = append(args, "--embed-thumbnail")
		}
		if opts.EmbedChapters {
			args = append(args, "--embed-chapters")
		}
		if opts.EmbedMetadata {
			args = append(args, "--embed-metadata")
		}
	}

	if cb := strings.TrimSpace(opts.CookiesBrowser); cb != "" && cb != "none" {
		if !validCookiesBrowser(cb) {
			return nil, ErrInvalidCookiesBrowser
		}
		args = append(args, "--cookies-from-browser", cb)
	}
	if cf := strings.TrimSpace(opts.CookiesFile); cf != "" {
		if _, err := os.Stat(cf); err != nil {
			return nil, ErrInvalidCookiesFile
		}
		args = append(args, "--cookies", cf)
	}
	if opts.ConcurrentFragments > 1 {
		args = append(args, "--concurrent-fragments", strconv.Itoa(opts.ConcurrentFragments))
	}
	if px := strings.TrimSpace(opts.ProxyURL); px != "" {
		u, err := url.Parse(px)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") || u.Host == "" {
			return nil, ErrInvalidProxyURL
		}
		args = append(args, "--proxy", px)
	}
	if rl := strings.TrimSpace(opts.RateLimit); rl != "" {
		cleanRL, err := ParseRateLimit(rl)
		if err != nil {
			return nil, err
		}
		args = append(args, "--limit-rate", cleanRL)
	}

	args = append(args, "--", cleanURL)
	return args, nil
}

func validateSafeArgValue(val string) error {
	if strings.HasPrefix(val, "-") {
		return ErrInvalidOption
	}
	if strings.ContainsAny(val, "\n\r\x00") {
		return ErrInvalidOption
	}
	return nil
}

func validCookiesBrowser(b string) bool {
	switch strings.ToLower(strings.TrimSpace(b)) {
	case "", "none", "chrome", "firefox", "safari", "edge", "brave", "chromium", "opera", "vivaldi":
		return true
	default:
		return false
	}
}

// FormatCommandPreview returns a human-readable, redacted yt-dlp command string.
func FormatCommandPreview(ytBin string, opts CommandOptions) (string, error) {
	args, err := BuildArgs(opts)
	if err != nil {
		return "", err
	}
	bin := "yt-dlp"
	if strings.TrimSpace(ytBin) != "" {
		bin = filepath.Base(ytBin)
	}
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, bin)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if i == len(args)-1 {
			a = pluginapi.RedactURL(a)
		} else if i > 0 && args[i-1] == "--proxy" {
			a = pluginapi.RedactURL(a)
		} else {
			a = pluginapi.RedactString(a)
		}
		if strings.ContainsAny(a, " \t\"'") {
			parts = append(parts, strconv.Quote(a))
		} else {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " "), nil
}

func isAudioOnlyFormat(fmtStr string) bool {
	switch strings.ToLower(strings.TrimSpace(fmtStr)) {
	case "mp3", "m4a", "wav", "opus", "flac":
		return true
	default:
		return false
	}
}

func buildVideoAudioSelector(vs, as string) string {
	if vs == "" {
		vs = "bestvideo"
	}
	if as == "" {
		as = "bestaudio"
	}
	if as == "none" {
		return vs
	}
	return fmt.Sprintf("%s+%s/best", vs, as)
}

func validTimestampArg(s string) bool {
	if s == "" {
		return true
	}
	parts := strings.Split(s, ":")
	if len(parts) > 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		if _, err := strconv.ParseFloat(p, 64); err != nil {
			return false
		}
	}
	return true
}

// FetchMetadataWithOptions runs `yt-dlp -J` to extract formats, storyboards, chapters, subtitles, and stream URL.
func FetchMetadataWithOptions(ctx context.Context, binaryPath, rawURL string, opts MetadataOptions) (*VideoMetadata, error) {
	cleanURL, err := ParseURL(rawURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(binaryPath) == "" {
		return nil, ErrMissingBinary
	}

	log := pluginapi.LoggerFromContext(ctx).With("component", "meta")
	started := time.Now()
	log.Debug("metadata fetch started", "url", pluginapi.RedactURL(cleanURL))

	args := []string{"-J", "--no-warnings", "--flat-playlist"}
	if cb := strings.TrimSpace(opts.CookiesBrowser); cb != "" && cb != "none" {
		if !validCookiesBrowser(cb) {
			return nil, ErrInvalidCookiesBrowser
		}
		args = append(args, "--cookies-from-browser", cb)
	}
	if cf := strings.TrimSpace(opts.CookiesFile); cf != "" {
		args = append(args, "--cookies", cf)
	}
	if px := strings.TrimSpace(opts.ProxyURL); px != "" {
		args = append(args, "--proxy", px)
	}
	args = append(args, "--", cleanURL)

	cmd := exec.CommandContext(ctx, binaryPath, args...)
	PrepareCommand(cmd)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderrTail := NewTailBuffer(64 * 1024)
	cmd.Stderr = stderrTail

	if err := cmd.Start(); err != nil {
		log.Error("metadata command start failed", "err", pluginapi.RedactString(err.Error()))
		return nil, fmt.Errorf("yt-dlp metadata start failed: %w", err)
	}

	data, readErr := io.ReadAll(io.LimitReader(stdoutPipe, maxMetaScanBytes+1))
	_, _ = io.Copy(io.Discard, stdoutPipe)
	waitErr := cmd.Wait()

	if readErr != nil {
		return nil, fmt.Errorf("read metadata output: %w", readErr)
	}
	if len(data) > maxMetaScanBytes {
		return nil, fmt.Errorf("metadata output exceeded %d MiB limit", maxMetaScanBytes/(1024*1024))
	}
	if waitErr != nil {
		msg := ExtractLastError(stderrTail.String())
		if msg == "" {
			msg = pluginapi.RedactString(waitErr.Error())
		}
		log.Error("metadata fetch failed", "duration_ms", time.Since(started).Milliseconds(), "stderr_tail", msg)
		return nil, fmt.Errorf("yt-dlp metadata failed: %s", msg)
	}

	meta, err := ParseMetadataJSON(data)
	if err != nil {
		log.Error("metadata JSON parse failed", "duration_ms", time.Since(started).Milliseconds(), "err", pluginapi.RedactString(err.Error()))
		return nil, err
	}
	log.Info("metadata fetch complete",
		"duration_ms", time.Since(started).Milliseconds(),
		"video_dur_s", int(meta.Duration),
		"formats", len(meta.Formats),
		"chapters", len(meta.Chapters),
		"has_storyboard", meta.Storyboard != nil,
		"is_playlist", meta.IsPlaylist,
	)
	return meta, nil
}

// ParseMetadataJSON decodes raw yt-dlp -J JSON into VideoMetadata.
func ParseMetadataJSON(data []byte) (*VideoMetadata, error) {
	var raw struct {
		ID             string              `json:"id"`
		Title          string              `json:"title"`
		Uploader       string              `json:"uploader"`
		Channel        string              `json:"channel"`
		Duration       float64             `json:"duration"`
		DurationString string              `json:"duration_string"`
		Thumbnail      string              `json:"thumbnail"`
		WebpageURL     string              `json:"webpage_url"`
		Type           string              `json:"_type"`
		PlaylistCount  int                 `json:"playlist_count"`
		Entries        []json.RawMessage   `json:"entries"`
		Chapters       []Chapter           `json:"chapters"`
		Subtitles      map[string][]any    `json:"subtitles"`
		AutoCaptions   map[string][]any    `json:"automatic_captions"`
		HTTPHeaders    map[string]string   `json:"http_headers"`
		Formats        []struct {
			FormatID       string               `json:"format_id"`
			Ext            string               `json:"ext"`
			Resolution     string               `json:"resolution"`
			Width          int                  `json:"width"`
			Height         int                  `json:"height"`
			FPS            float64              `json:"fps"`
			VCodec         string               `json:"vcodec"`
			ACodec         string               `json:"acodec"`
			FormatNote     string               `json:"format_note"`
			Protocol       string               `json:"protocol"`
			Filesize       int64                `json:"filesize"`
			FilesizeApprox int64                `json:"filesize_approx"`
			TBR                float64              `json:"tbr"`
			ABR                float64              `json:"abr"`
			LanguagePreference int                  `json:"language_preference"`
			URL                string               `json:"url"`
			HTTPHeaders    map[string]string    `json:"http_headers"`
			Rows           int                  `json:"rows"`
			Columns        int                  `json:"columns"`
			Fragments      []StoryboardFragment `json:"fragments"`
		} `json:"formats"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse metadata JSON: %w", err)
	}

	uploader := raw.Uploader
	if uploader == "" {
		uploader = raw.Channel
	}
	meta := &VideoMetadata{
		ID:             raw.ID,
		Title:          raw.Title,
		Uploader:       uploader,
		Duration:       raw.Duration,
		DurationString: raw.DurationString,
		Thumbnail:      raw.Thumbnail,
		WebpageURL:     raw.WebpageURL,
		IsPlaylist:     raw.Type == "playlist" || len(raw.Entries) > 0,
		PlaylistCount:  raw.PlaylistCount,
		Chapters:       raw.Chapters,
		HTTPHeaders:    mergeHTTPHeaders(raw.HTTPHeaders, nil),
	}
	if meta.PlaylistCount == 0 && len(raw.Entries) > 0 {
		meta.PlaylistCount = len(raw.Entries)
	}

	type playableCandidate struct {
		url     string
		ext     string
		headers map[string]string
		width   int
		height  int
		tbr     float64
		abr     float64
		score   int
	}
	type audioCandidate struct {
		url        string
		headers    map[string]string
		abr        float64
		langPref   int
		isDefault  bool
		isAAC      bool
		nonDRC     bool
	}

	var bestSB *StoryboardSpec
	bestSBScore := -1
	var fallbackStream string
	var hasAnyAudio bool
	var bestProgressive, bestMuxedHLS, bestVideoOnlyHLS *playableCandidate
	var bestAudioOnlyHLS *audioCandidate

	for _, f := range raw.Formats {
		if f.FormatNote == "storyboard" || (len(f.Fragments) > 0 && f.Rows > 0 && f.Columns > 0) {
			score := f.Width * f.Height
			if score > bestSBScore && len(f.Fragments) > 0 {
				bestSBScore = score
				bestSB = &StoryboardSpec{
					Width:       f.Width,
					Height:      f.Height,
					Rows:        f.Rows,
					Columns:     f.Columns,
					FPS:         f.FPS,
					Fragments:   f.Fragments,
					HTTPHeaders: mergeHTTPHeaders(raw.HTTPHeaders, f.HTTPHeaders),
				}
			}
			continue
		}

		fi := FormatInfo{
			FormatID:       f.FormatID,
			Ext:            f.Ext,
			Resolution:     f.Resolution,
			Width:          f.Width,
			Height:         f.Height,
			FPS:            f.FPS,
			VCodec:         f.VCodec,
			ACodec:         f.ACodec,
			FormatNote:     f.FormatNote,
			Protocol:       f.Protocol,
			Filesize:       f.Filesize,
			FilesizeApprox: f.FilesizeApprox,
			TBR:            f.TBR,
			URL:            f.URL,
			HTTPHeaders:    f.HTTPHeaders,
		}
		meta.Formats = append(meta.Formats, fi)

		hasVideo := f.VCodec != "" && f.VCodec != "none"
		hasAudio := f.ACodec != "" && f.ACodec != "none"
		if hasAudio {
			hasAnyAudio = true
		}

		proto := strings.ToLower(strings.TrimSpace(f.Protocol))
		isProgressiveHTTP := proto == "" || proto == "http" || proto == "https"
		isHLS := proto == "m3u8" || proto == "m3u8_native"

		// Prefer a progressive MP4/WebM stream (or <=720p video stream) for fast ffmpeg frame seeking.
		if f.URL != "" && hasVideo && strings.HasPrefix(f.URL, "http") {
			if hasAudio && f.Height <= 720 {
				meta.StreamURL = f.URL
			} else if fallbackStream == "" && f.Height <= 720 {
				fallbackStream = f.URL
			}

			extLower := strings.ToLower(strings.TrimSpace(f.Ext))
			vcLower := strings.ToLower(strings.TrimSpace(f.VCodec))
			isH264 := strings.HasPrefix(vcLower, "avc1") || strings.Contains(vcLower, "h264")
			if isProgressiveHTTP && extLower == "mp4" && hasAudio && f.Height <= 720 {
				score := 15000 + f.Height
				if isH264 {
					score = 20000 + f.Height
				}
				if bestProgressive == nil || score > bestProgressive.score {
					bestProgressive = &playableCandidate{
						url:     f.URL,
						ext:     ".mp4",
						headers: mergeHTTPHeaders(raw.HTTPHeaders, f.HTTPHeaders),
						width:   f.Width,
						height:  f.Height,
						tbr:     f.TBR,
						score:   score,
					}
				}
			} else if isHLS && f.Height <= 720 {
				score := 5000 + f.Height
				if isH264 {
					score = 10000 + f.Height
				}
				cand := &playableCandidate{
					url:     f.URL,
					ext:     ".m3u8",
					headers: mergeHTTPHeaders(raw.HTTPHeaders, f.HTTPHeaders),
					width:   f.Width,
					height:  f.Height,
					tbr:     f.TBR,
					score:   score,
				}
				if hasAudio {
					if bestMuxedHLS == nil || score > bestMuxedHLS.score {
						bestMuxedHLS = cand
					}
				} else {
					if bestVideoOnlyHLS == nil || score > bestVideoOnlyHLS.score {
						bestVideoOnlyHLS = cand
					}
				}
			}
		} else if isHLS && !hasVideo && hasAudio && f.URL != "" && strings.HasPrefix(f.URL, "http") {
			noteLower := strings.ToLower(f.FormatNote)
			acLower := strings.ToLower(strings.TrimSpace(f.ACodec))
			br := f.ABR
			if br <= 0 {
				br = f.TBR
			}
			cand := &audioCandidate{
				url:       f.URL,
				headers:   mergeHTTPHeaders(raw.HTTPHeaders, f.HTTPHeaders),
				abr:       br,
				langPref:  f.LanguagePreference,
				isDefault: strings.Contains(noteLower, "default") || strings.Contains(noteLower, "original"),
				isAAC:     strings.HasPrefix(acLower, "mp4a") || strings.Contains(acLower, "aac"),
				nonDRC:    !strings.Contains(noteLower, "drc"),
			}
			better := bestAudioOnlyHLS == nil
			if !better {
				b := bestAudioOnlyHLS
				switch {
				case cand.langPref != b.langPref:
					better = cand.langPref > b.langPref
				case cand.isDefault != b.isDefault:
					better = cand.isDefault
				case cand.isAAC != b.isAAC:
					better = cand.isAAC
				case cand.nonDRC != b.nonDRC:
					better = cand.nonDRC
				case cand.abr != b.abr:
					better = cand.abr > b.abr
				}
			}
			if better {
				bestAudioOnlyHLS = cand
			}
		}
	}

	switch {
	case bestProgressive != nil:
		meta.PlayableURL = bestProgressive.url
		meta.PlayableExt = bestProgressive.ext
		meta.PlayableHeaders = bestProgressive.headers
		meta.PlayableWidth = bestProgressive.width
		meta.PlayableHeight = bestProgressive.height
	case bestMuxedHLS != nil:
		meta.PlayableURL = bestMuxedHLS.url
		meta.PlayableExt = bestMuxedHLS.ext
		meta.PlayableHeaders = bestMuxedHLS.headers
		meta.PlayableWidth = bestMuxedHLS.width
		meta.PlayableHeight = bestMuxedHLS.height
	case bestVideoOnlyHLS != nil && bestAudioOnlyHLS != nil:
		meta.PlayableURL = bestVideoOnlyHLS.url
		meta.PlayableExt = bestVideoOnlyHLS.ext
		meta.PlayableHeaders = bestVideoOnlyHLS.headers
		meta.PlayableAudioURL = bestAudioOnlyHLS.url
		meta.PlayableAudioHeaders = bestAudioOnlyHLS.headers
		meta.PlayableWidth = bestVideoOnlyHLS.width
		meta.PlayableHeight = bestVideoOnlyHLS.height
		if bw := int((bestVideoOnlyHLS.tbr + bestAudioOnlyHLS.abr) * 1000); bw > 0 {
			meta.PlayableBandwidth = bw
		}
	case bestVideoOnlyHLS != nil && !hasAnyAudio:
		meta.PlayableURL = bestVideoOnlyHLS.url
		meta.PlayableExt = bestVideoOnlyHLS.ext
		meta.PlayableHeaders = bestVideoOnlyHLS.headers
		meta.PlayableWidth = bestVideoOnlyHLS.width
		meta.PlayableHeight = bestVideoOnlyHLS.height
	}
	if meta.StreamURL == "" {
		if meta.PlayableURL != "" {
			meta.StreamURL = meta.PlayableURL
		} else {
			meta.StreamURL = fallbackStream
		}
	}
	meta.Storyboard = bestSB

	seenLang := make(map[string]bool)
	for code := range raw.Subtitles {
		if code == "" || seenLang[code] {
			continue
		}
		seenLang[code] = true
		meta.SubtitleLangs = append(meta.SubtitleLangs, SubtitleLang{Code: code, Name: code, Auto: false})
	}
	for code := range raw.AutoCaptions {
		if code == "" || seenLang[code] {
			continue
		}
		seenLang[code] = true
		meta.SubtitleLangs = append(meta.SubtitleLangs, SubtitleLang{Code: code, Name: code + " (auto)", Auto: true})
	}
	sort.Slice(meta.SubtitleLangs, func(i, j int) bool {
		if meta.SubtitleLangs[i].Auto != meta.SubtitleLangs[j].Auto {
			return !meta.SubtitleLangs[i].Auto
		}
		return meta.SubtitleLangs[i].Code < meta.SubtitleLangs[j].Code
	})
	if len(meta.SubtitleLangs) > 16 {
		meta.SubtitleLangs = meta.SubtitleLangs[:16]
	}

	return meta, nil
}

// EstimateClipBytes estimates full and trimmed clip byte sizes from metadata formats.
func EstimateClipBytes(meta *VideoMetadata, videoStream, audioStream, outputFormat string, startSec, endSec float64) (fullBytes, clipBytes int64) {
	if meta == nil || len(meta.Formats) == 0 {
		return 0, 0
	}
	audioOnly := isAudioOnlyFormat(outputFormat) || videoStream == "none"

	var maxH int
	switch {
	case strings.Contains(videoStream, "2160"):
		maxH = 2160
	case strings.Contains(videoStream, "1440"):
		maxH = 1440
	case strings.Contains(videoStream, "1080"):
		maxH = 1080
	case strings.Contains(videoStream, "720"):
		maxH = 720
	case strings.Contains(videoStream, "480"):
		maxH = 480
	case strings.Contains(videoStream, "360"):
		maxH = 360
	}

	var bestV, bestA FormatInfo
	for _, f := range meta.Formats {
		sz := formatBytes(f, meta.Duration)
		if sz <= 0 {
			continue
		}
		if f.VCodec != "" && f.VCodec != "none" {
			if maxH > 0 && f.Height > maxH {
				continue
			}
			if f.Height > bestV.Height || (f.Height == bestV.Height && sz > formatBytes(bestV, meta.Duration)) {
				bestV = f
			}
		} else if f.ACodec != "" && f.ACodec != "none" {
			if f.TBR > bestA.TBR || sz > formatBytes(bestA, meta.Duration) {
				bestA = f
			}
		}
	}

	if audioOnly {
		fullBytes = formatBytes(bestA, meta.Duration)
	} else {
		fullBytes = formatBytes(bestV, meta.Duration)
		if audioStream != "none" {
			fullBytes += formatBytes(bestA, meta.Duration)
		}
	}
	if fullBytes <= 0 {
		return 0, 0
	}
	if meta.Duration > 0 && endSec > startSec && (startSec > 0 || endSec < meta.Duration) {
		ratio := (endSec - startSec) / meta.Duration
		if ratio > 1 {
			ratio = 1
		}
		clipBytes = int64(float64(fullBytes) * ratio)
	} else {
		clipBytes = fullBytes
	}
	return fullBytes, clipBytes
}

func formatBytes(f FormatInfo, duration float64) int64 {
	if f.Filesize > 0 {
		return f.Filesize
	}
	if f.FilesizeApprox > 0 {
		return f.FilesizeApprox
	}
	if f.TBR > 0 && duration > 0 {
		return int64((f.TBR * 1000 / 8) * duration)
	}
	return 0
}

// CodecCompatibility returns a short human-readable codec/container compatibility hint.
func CodecCompatibility(meta *VideoMetadata, videoStream, audioStream, outputFormat string) (label string, compatible bool) {
	switch strings.ToLower(strings.TrimSpace(outputFormat)) {
	case "txt":
		return "TXT · Transcript", true
	case "srt":
		return "SRT · Subtitles", true
	case "vtt":
		return "VTT · Subtitles", true
	}
	if isAudioOnlyFormat(outputFormat) || videoStream == "none" {
		return strings.ToUpper(outputFormat) + " · Audio", true
	}
	if outputFormat == "gif" {
		return "Animated GIF", true
	}
	if outputFormat == "mkv" || outputFormat == "webm" {
		return strings.ToUpper(outputFormat) + " · Universal (VLC/Web)", true
	}
	if meta != nil {
		hasH264 := false
		for _, f := range meta.Formats {
			if strings.HasPrefix(f.VCodec, "avc1") || strings.Contains(strings.ToLower(f.VCodec), "h264") {
				hasH264 = true
				break
			}
		}
		if hasH264 {
			return "H.264/AAC · Universal", true
		}
		return "VP9/AV1 · Modern Players", false
	}
	return "Auto Container", true
}

// ExportGIF converts a downloaded video clip into a high-quality palette-optimized GIF using ffmpeg.
func ExportGIF(ctx context.Context, ffmpegBin, inputVideo, outGIF string) error {
	if strings.TrimSpace(ffmpegBin) == "" {
		return ErrMissingFFmpeg
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "meta")
	started := time.Now()
	args := []string{
		"-y",
		"-i", inputVideo,
		"-vf", "fps=15,scale=480:-1:flags=lanczos,split[s0][s1];[s0]palettegen[p];[s1][p]paletteuse",
		outGIF,
	}
	cmd := exec.CommandContext(ctx, ffmpegBin, args...)
	PrepareCommand(cmd)
	stderrTail := NewTailBuffer(64 * 1024)
	cmd.Stderr = stderrTail
	if err := cmd.Run(); err != nil {
		msg := ExtractLastError(stderrTail.String())
		log.Error("GIF export failed", "duration_ms", time.Since(started).Milliseconds(), "stderr_tail", msg)
		return fmt.Errorf("%w: %s", ErrGIFExportFailed, msg)
	}
	log.Info("GIF export complete", "file", filepath.Base(outGIF), "duration_ms", time.Since(started).Milliseconds())
	return nil
}

// CleanTranscript strips VTT/SRT metadata, cue timestamps, inline tags, and consecutive duplicate lines into clean .txt.
func CleanTranscript(srcPath, dstPath string) error {
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTranscriptFailed, err)
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	var out []string
	lastLine := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line == "WEBVTT" ||
			strings.HasPrefix(line, "Kind:") ||
			strings.HasPrefix(line, "Language:") ||
			strings.HasPrefix(line, "NOTE") ||
			strings.Contains(line, "-->") {
			continue
		}
		if _, err := strconv.Atoi(line); err == nil {
			continue
		}
		cleaned := stripInlineTags(line)
		if cleaned == "" || cleaned == lastLine {
			continue
		}
		lastLine = cleaned
		out = append(out, cleaned)
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%w: %v", ErrTranscriptFailed, err)
	}
	content := strings.Join(out, "\n") + "\n"
	if err := os.WriteFile(dstPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("%w: %v", ErrTranscriptFailed, err)
	}
	return nil
}

func stripInlineTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		if r == '<' {
			inTag = true
			continue
		}
		if r == '>' {
			inTag = false
			continue
		}
		if !inTag {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// ResolveBinary finds yt-dlp from custom path, plugin data dir, or system PATH.
func ResolveBinary(customPath, dataDir string) (string, error) {
	return resolveExecutable(customPath, dataDir, "yt-dlp", ErrMissingBinary)
}

// ResolveFFmpeg finds ffmpeg from custom path, plugin data dir, or system PATH.
func ResolveFFmpeg(customPath, dataDir string) (string, error) {
	return resolveExecutable(customPath, dataDir, "ffmpeg", ErrMissingFFmpeg)
}

func resolveExecutable(customPath, dataDir, baseName string, missingErr error) (string, error) {
	if p := strings.TrimSpace(customPath); p != "" {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	binName := baseName
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	if strings.TrimSpace(dataDir) != "" {
		localBin := filepath.Join(dataDir, "bin", binName)
		if info, err := os.Stat(localBin); err == nil && !info.IsDir() {
			return localBin, nil
		}
	}
	if p, err := exec.LookPath(binName); err == nil {
		return p, nil
	}
	return "", missingErr
}

// ReleaseAssetURL returns the official yt-dlp binary URL for the current OS/arch.
func ReleaseAssetURL() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		return ytDlpBaseURL + "yt-dlp_macos", nil
	case "linux":
		if runtime.GOARCH == "arm64" {
			return ytDlpBaseURL + "yt-dlp_linux_aarch64", nil
		}
		return ytDlpBaseURL + "yt-dlp_linux", nil
	case "windows":
		return ytDlpBaseURL + "yt-dlp.exe", nil
	default:
		return "", ErrUnsupportedPlatform
	}
}

// FFmpegAssetURL returns the standalone ffbinaries archive URL for the current OS/arch.
func FFmpegAssetURL() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		return ffbinariesBaseURL + "ffmpeg-6.1-macos-64.zip", nil
	case "linux":
		if runtime.GOARCH == "arm64" {
			return ffbinariesBaseURL + "ffmpeg-6.1-linux-arm64.zip", nil
		}
		return ffbinariesBaseURL + "ffmpeg-6.1-linux-64.zip", nil
	case "windows":
		return ffbinariesBaseURL + "ffmpeg-6.1-win-64.zip", nil
	default:
		return "", ErrUnsupportedPlatform
	}
}

// EnsureYTDLP downloads yt-dlp into dataDir/bin using HTTP Range resume.
func EnsureYTDLP(ctx context.Context, dataDir string, onProgress func(done, total int64)) (string, error) {
	return EnsureYTDLPInDir(ctx, filepath.Join(dataDir, "bin"), onProgress)
}

// EnsureYTDLPInDir downloads yt-dlp directly into targetDir using HTTP Range resume.
func EnsureYTDLPInDir(ctx context.Context, targetDir string, onProgress func(done, total int64)) (string, error) {
	assetURL, err := ReleaseAssetURL()
	if err != nil {
		return "", err
	}
	binName := "yt-dlp"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	dest := filepath.Join(targetDir, binName)
	log := pluginapi.LoggerFromContext(ctx).With("component", "binary")
	log.Info("downloading yt-dlp", "dest", filepath.Base(dest))
	if err := DownloadFileResumable(ctx, httpClient, assetURL, dest, 0o755, onProgress); err != nil {
		log.Error("yt-dlp download failed", "err", pluginapi.RedactString(err.Error()))
		return "", err
	}
	log.Info("yt-dlp ready", "file", filepath.Base(dest))
	return dest, nil
}

// EnsureFFmpeg downloads and extracts ffmpeg into dataDir/bin using HTTP Range resume.
func EnsureFFmpeg(ctx context.Context, dataDir string, onProgress func(done, total int64)) (string, error) {
	return EnsureFFmpegInDir(ctx, filepath.Join(dataDir, "bin"), onProgress)
}

// EnsureFFmpegInDir downloads and extracts ffmpeg directly into targetDir using HTTP Range resume.
func EnsureFFmpegInDir(ctx context.Context, targetDir string, onProgress func(done, total int64)) (string, error) {
	assetURL, err := FFmpegAssetURL()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", err
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "binary")
	log.Info("downloading ffmpeg", "target_dir", filepath.Base(targetDir))
	zipDest := filepath.Join(targetDir, "ffmpeg.zip")
	if err := DownloadFileResumable(ctx, httpClient, assetURL, zipDest, 0o644, onProgress); err != nil {
		log.Error("ffmpeg download failed", "err", pluginapi.RedactString(err.Error()))
		return "", err
	}
	defer os.Remove(zipDest)

	binName := "ffmpeg"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	dest := filepath.Join(targetDir, binName)
	if err := extractSingleBinaryFromZip(ctx, zipDest, binName, dest); err != nil {
		log.Error("ffmpeg extract failed", "err", pluginapi.RedactString(err.Error()))
		return "", err
	}
	log.Info("ffmpeg ready", "file", filepath.Base(dest))
	return dest, nil
}

// UpdateYTDLP runs `yt-dlp -U` to update the engine in-place.
func UpdateYTDLP(ctx context.Context, binaryPath string) (string, error) {
	if strings.TrimSpace(binaryPath) == "" {
		return "", ErrMissingBinary
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "binary")
	started := time.Now()
	log.Info("updating yt-dlp", "bin", filepath.Base(binaryPath))
	cmd := exec.CommandContext(ctx, binaryPath, "-U")
	PrepareCommand(cmd)
	outTail := NewTailBuffer(64 * 1024)
	cmd.Stdout = outTail
	cmd.Stderr = outTail
	if err := cmd.Run(); err != nil {
		msg := ExtractLastError(outTail.String())
		if msg == "" {
			msg = pluginapi.RedactString(err.Error())
		}
		log.Error("yt-dlp update failed", "duration_ms", time.Since(started).Milliseconds(), "err", msg)
		return "", fmt.Errorf("yt-dlp -U failed: %s", msg)
	}
	summary := ExtractLastError(outTail.String())
	if summary == "" {
		summary = "yt-dlp is up to date"
	}
	log.Info("yt-dlp update complete", "duration_ms", time.Since(started).Milliseconds())
	return summary, nil
}

// DownloadFileResumable downloads rawURL to dest with HTTP Range resume, HTTP 416 reset,
// exponential backoff, a 256 MiB response cap, and up to 3 retry attempts.
func DownloadFileResumable(ctx context.Context, client *http.Client, rawURL, dest string, mode os.FileMode, onProgress func(done, total int64)) error {
	if client == nil {
		client = httpClient
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "binary")
	partPath := dest + ".part"

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			_ = os.Remove(partPath)
			return ctx.Err()
		}
		var offset int64
		if info, err := os.Stat(partPath); err == nil {
			offset = info.Size()
		}
		if offset > maxDownloadBytes {
			_ = os.Remove(partPath)
			offset = 0
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return err
		}
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			log.Warn("download request failed", "attempt", attempt+1, "err", pluginapi.RedactString(err.Error()))
			if err := waitDownloadBackoff(ctx, attempt); err != nil {
				_ = os.Remove(partPath)
				return err
			}
			continue
		}

		if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
			resp.Body.Close()
			_ = os.Remove(partPath)
			log.Warn("HTTP 416 range reset", "attempt", attempt+1)
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		if resp.StatusCode == http.StatusOK && offset > 0 {
			offset = 0
		} else if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			log.Warn("download unexpected HTTP status", "attempt", attempt+1, "status", resp.StatusCode)
			if err := waitDownloadBackoff(ctx, attempt); err != nil {
				_ = os.Remove(partPath)
				return err
			}
			continue
		}

		if resp.ContentLength > 0 && offset+resp.ContentLength > maxDownloadBytes {
			resp.Body.Close()
			_ = os.Remove(partPath)
			return fmt.Errorf("download exceeds %d MiB safety limit", maxDownloadBytes/(1024*1024))
		}

		flags := os.O_CREATE | os.O_WRONLY
		if offset > 0 && resp.StatusCode == http.StatusPartialContent {
			flags |= os.O_APPEND
		} else {
			flags |= os.O_TRUNC
			offset = 0
		}

		f, err := os.OpenFile(partPath, flags, mode)
		if err != nil {
			resp.Body.Close()
			return err
		}

		total := resp.ContentLength
		if total > 0 && offset > 0 {
			total += offset
		}
		written := offset
		buf := make([]byte, 128*1024)
		var lastEmit time.Time
		copyErr := func() error {
			defer f.Close()
			defer resp.Body.Close()
			for {
				n, rerr := resp.Body.Read(buf)
				if n > 0 {
					if written+int64(n) > maxDownloadBytes {
						return fmt.Errorf("download exceeds %d MiB safety limit", maxDownloadBytes/(1024*1024))
					}
					if _, werr := f.Write(buf[:n]); werr != nil {
						return werr
					}
					written += int64(n)
					now := time.Now()
					if onProgress != nil && (lastEmit.IsZero() || now.Sub(lastEmit) >= 100*time.Millisecond) {
						lastEmit = now
						onProgress(written, total)
					}
				}
				if rerr == io.EOF {
					return nil
				}
				if rerr != nil {
					return rerr
				}
			}
		}()

		if copyErr == nil {
			if onProgress != nil {
				onProgress(written, total)
			}
			if err := os.Chmod(partPath, mode); err != nil {
				return err
			}
			if err := os.Rename(partPath, dest); err != nil {
				if runtime.GOOS == "windows" {
					_ = os.Remove(dest)
					if rerr := os.Rename(partPath, dest); rerr == nil {
						return nil
					}
				}
				return err
			}
			return nil
		}
		lastErr = copyErr
		if ctx.Err() != nil {
			_ = os.Remove(partPath)
			return ctx.Err()
		}
		if strings.Contains(copyErr.Error(), "safety limit") {
			_ = os.Remove(partPath)
			return copyErr
		}
		log.Warn("download stream interrupted", "attempt", attempt+1, "err", pluginapi.RedactString(copyErr.Error()))
		if err := waitDownloadBackoff(ctx, attempt); err != nil {
			_ = os.Remove(partPath)
			return err
		}
	}
	return lastErr
}

func waitDownloadBackoff(ctx context.Context, attempt int) error {
	delay := 500 * time.Millisecond << attempt
	if delay > 4*time.Second {
		delay = 4 * time.Second
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func extractSingleBinaryFromZip(ctx context.Context, zipPath, targetName, destPath string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	log := pluginapi.LoggerFromContext(ctx).With("component", "binary")
	for _, f := range r.File {
		if filepath.Base(f.Name) != targetName || f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			log.Error("rejected symlink in downloaded archive", "entry", f.Name)
			return fmt.Errorf("refusing symlink entry %q in archive", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.CreateTemp(filepath.Dir(destPath), ".mtools-extract-*")
		if err != nil {
			rc.Close()
			return err
		}
		tmp := out.Name()
		written, copyErr := io.Copy(out, io.LimitReader(rc, maxDownloadBytes+1))
		if copyErr == nil && written > maxDownloadBytes {
			copyErr = fmt.Errorf("extracted binary exceeds %d MiB safety limit", maxDownloadBytes/(1024*1024))
		}
		syncErr := out.Sync()
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil || syncErr != nil || closeErr != nil {
			_ = os.Remove(tmp)
			if copyErr != nil {
				return copyErr
			}
			if syncErr != nil {
				return syncErr
			}
			return closeErr
		}
		if err := os.Chmod(tmp, 0o755); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, destPath); err != nil {
			if runtime.GOOS == "windows" {
				_ = os.Remove(destPath)
				if rerr := os.Rename(tmp, destPath); rerr == nil {
					return nil
				}
			}
			_ = os.Remove(tmp)
			return err
		}
		return nil
	}
	return fmt.Errorf("%s not found in downloaded archive", targetName)
}

func mergeHTTPHeaders(base, override map[string]string) map[string]string {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	out := make(map[string]string, len(base)+len(override))
	for k, v := range base {
		if strings.TrimSpace(k) != "" && v != "" {
			out[k] = v
		}
	}
	for k, v := range override {
		if strings.TrimSpace(k) != "" && v != "" {
			out[k] = v
		}
	}
	return out
}
