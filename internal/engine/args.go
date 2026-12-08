package engine

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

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
