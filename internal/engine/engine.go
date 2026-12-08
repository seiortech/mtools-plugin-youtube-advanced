package engine

import (
	"errors"
	"net/http"
	"time"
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
	ErrMissingBinary         = errors.New("yt-dlp executable is missing")
	ErrMissingFFmpeg         = errors.New("ffmpeg executable is missing")
	ErrInvalidURL            = errors.New("enter a valid http or https media URL")
	ErrInvalidTimeRange      = errors.New("invalid time-range format; use HH:MM:SS or MM:SS")
	ErrInvalidProxyURL       = errors.New("invalid proxy URL; use http://, https://, or socks5://")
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
	ID                   string
	Title                string
	Uploader             string
	Duration             float64
	DurationString       string
	Thumbnail            string
	WebpageURL           string
	IsPlaylist           bool
	PlaylistCount        int
	Formats              []FormatInfo
	Chapters             []Chapter
	Storyboard           *StoryboardSpec
	SubtitleLangs        []SubtitleLang
	StreamURL            string
	HTTPHeaders          map[string]string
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
