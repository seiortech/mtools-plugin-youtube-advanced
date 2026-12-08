package preview

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

var hlsAttrURIPattern = regexp.MustCompile(`URI="([^"]+)"`)

func servePairedHLSMaster(w http.ResponseWriter, r *http.Request, tok string, src *streamSource) {
	bw := src.bandwidth
	if bw < 500000 {
		bw = 1500000
	}
	resAttr := ""
	if src.width > 0 && src.height > 0 {
		resAttr = fmt.Sprintf(",RESOLUTION=%dx%d", src.width, src.height)
	}
	master := fmt.Sprintf("#EXTM3U\n#EXT-X-VERSION:4\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"audio\",NAME=\"Audio\",DEFAULT=YES,AUTOSELECT=YES,URI=\"/s/%s/%d/audio.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=%d%s,AUDIO=\"audio\"\n/s/%s/%d/video.m3u8\n",
		tok, src.rev, bw, resAttr, tok, src.rev)
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(master)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, master)
}

func rewriteHLSPlaylist(body string, baseURL *url.URL, tok string, src *streamSource, headers map[string]string, isAudio bool) string {
	isFMP4 := strings.Contains(body, "#EXT-X-MAP:")
	lines := strings.Split(body, "\n")
	out := make([]string, 0, len(lines))
	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			out = append(out, line)
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if strings.Contains(line, `URI="`) {
				line = hlsAttrURIPattern.ReplaceAllStringFunc(line, func(match string) string {
					sub := hlsAttrURIPattern.FindStringSubmatch(match)
					if len(sub) != 2 {
						return match
					}
					if proxied, ok := registerHLSSegmentURL(baseURL, sub[1], tok, src, headers, isAudio, isFMP4); ok {
						return `URI="` + proxied + `"`
					}
					return match
				})
			}
			out = append(out, line)
			continue
		}
		if proxied, ok := registerHLSSegmentURL(baseURL, trimmed, tok, src, headers, isAudio, isFMP4); ok {
			out = append(out, proxied)
		} else {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func registerHLSSegmentURL(baseURL *url.URL, rawRef, tok string, src *streamSource, headers map[string]string, isAudio, isFMP4 bool) (string, bool) {
	if baseURL == nil || src == nil || rawRef == "" {
		return "", false
	}
	ref, err := url.Parse(rawRef)
	if err != nil {
		return "", false
	}
	resolved := baseURL.ResolveReference(ref)
	sch := strings.ToLower(resolved.Scheme)
	if sch != "http" && sch != "https" {
		return "", false
	}
	target := resolved.String()
	segExt := sanitizeSegmentExt(path.Ext(resolved.Path), isFMP4)
	trackPrefix := "v|"
	if isAudio {
		trackPrefix = "a|"
	}
	dedupeKey := trackPrefix + target

	src.segMu.Lock()
	defer src.segMu.Unlock()
	if src.segByID == nil {
		src.segByID = make(map[string]hlsSegment)
	}
	if src.segByURL == nil {
		src.segByURL = make(map[string]string)
	}
	if id, ok := src.segByURL[dedupeKey]; ok {
		return fmt.Sprintf("/s/%s/%d/seg/%s%s", tok, src.rev, id, segExt), true
	}
	if len(src.segByID) >= maxHLSSegments {
		return "", false
	}
	src.segSeq++
	id := strconv.FormatUint(src.segSeq, 10)
	src.segByID[id] = hlsSegment{url: target, headers: headers, isAudio: isAudio}
	src.segByURL[dedupeKey] = id
	return fmt.Sprintf("/s/%s/%d/seg/%s%s", tok, src.rev, id, segExt), true
}

// NewHTTPClient returns a proxy-configured HTTP client with safe redirect checks.
func NewHTTPClient(proxyURL string) (*http.Client, error) {
	return buildStreamClient(proxyURL)
}

func buildStreamClient(proxyURL string) (*http.Client, error) {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	if px := strings.TrimSpace(proxyURL); px != "" {
		u, err := url.Parse(px)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") {
			return nil, engine.ErrInvalidProxyURL
		}
		tr.Proxy = http.ProxyURL(u)
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			sch := strings.ToLower(req.URL.Scheme)
			if sch != "http" && sch != "https" {
				return errors.New("disallowed redirect scheme")
			}
			return nil
		},
	}, nil
}

func cloneSafeHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "user-agent", "referer", "origin", "accept", "accept-language", "cookie":
			if v != "" {
				out[k] = v
			}
		}
	}
	return out
}

func sanitizeVideoExt(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".mp4", "mp4":
		return ".mp4"
	case ".mov", "mov":
		return ".mov"
	case ".webm", "webm":
		return ".webm"
	case ".m3u8", "m3u8":
		return ".m3u8"
	default:
		return ".mp4"
	}
}

func sanitizeSegmentExt(ext string, isFMP4 bool) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".m3u8":
		return ".m3u8"
	case ".ts":
		return ".ts"
	case ".m4s":
		return ".m4s"
	case ".mp4":
		return ".mp4"
	case ".aac":
		return ".aac"
	case ".key":
		return ".key"
	default:
		if isFMP4 {
			return ".m4s"
		}
		return ".ts"
	}
}

func defaultContentTypeForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".m3u8":
		return "application/vnd.apple.mpegurl"
	case ".ts":
		return "video/mp2t"
	case ".m4s":
		return "video/iso.segment"
	case ".aac":
		return "audio/aac"
	default:
		return "video/mp4"
	}
}

// DownloadPreviewProxy downloads a lightweight 360p/480p progressive MP4 into
// assetsDir (capped at 240 MiB) as a reliable local playback fallback.
func DownloadPreviewProxy(ctx context.Context, ytdlpBin, ffmpegBin, rawURL, outPath string, opts engine.MetadataOptions, onProgress func(pct float64, detail string)) error {
	log := pluginapi.LoggerFromContext(ctx).With("component", "preview")
	cleanURL, err := engine.ParseURL(rawURL)
	if err != nil {
		log.Warn("preview proxy rejected invalid URL", "err", pluginapi.RedactString(err.Error()))
		return err
	}
	if strings.TrimSpace(ytdlpBin) == "" {
		return engine.ErrMissingBinary
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	log.Info("downloading 360p preview proxy", "url", pluginapi.RedactURL(cleanURL), "file", filepath.Base(outPath))

	tmpPath := outPath + ".part.mp4"
	_ = os.Remove(tmpPath)
	_ = os.Remove(tmpPath + ".part")

	fmtSelector := "best[height<=480][vcodec^=avc1][acodec!=none][ext=mp4]/best[height<=480][acodec!=none][ext=mp4]/best[height<=480][acodec!=none]/best"
	if strings.TrimSpace(ffmpegBin) != "" {
		fmtSelector = "best[height<=480][vcodec^=avc1][acodec!=none][ext=mp4]/best[height<=480][acodec!=none][ext=mp4]/bestvideo[height<=480][vcodec^=avc1]+bestaudio[acodec^=mp4a]/bestvideo[height<=480]+bestaudio/best[height<=480][acodec!=none]/best"
	}
	args := []string{
		"--newline",
		"--no-colors",
		"--no-playlist",
		"--max-filesize", "240M",
		"-f", fmtSelector,
		"--merge-output-format", "mp4",
		"-o", tmpPath,
	}
	if ff := strings.TrimSpace(ffmpegBin); ff != "" {
		args = append(args, "--ffmpeg-location", ff)
	}
	if cb := strings.TrimSpace(opts.CookiesBrowser); cb != "" && cb != "none" {
		args = append(args, "--cookies-from-browser", cb)
	}
	if cf := strings.TrimSpace(opts.CookiesFile); cf != "" {
		args = append(args, "--cookies", cf)
	}
	if px := strings.TrimSpace(opts.ProxyURL); px != "" {
		args = append(args, "--proxy", px)
	}
	args = append(args, "--", cleanURL)

	cmd := exec.CommandContext(ctx, ytdlpBin, args...)
	engine.PrepareCommand(cmd)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderrTail := engine.NewTailBuffer(64 * 1024)
	cmd.Stderr = stderrTail

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start preview download: %w", err)
	}

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		if pct, detail, ok := engine.ParseProgressLine(scanner.Text()); ok && onProgress != nil {
			onProgress(pct, detail)
		}
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil || waitErr != nil {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + ".part")
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg := engine.ExtractLastError(stderrTail.String())
		if msg == "" {
			msg = pluginapi.RedactString(waitErr.Error())
		}
		return fmt.Errorf("preview download failed: %s", msg)
	}

	info, err := os.Stat(tmpPath)
	if err != nil || info.Size() <= 0 {
		_ = os.Remove(tmpPath)
		return errors.New("preview download produced empty file")
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
