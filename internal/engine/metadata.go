package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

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
		ID             string            `json:"id"`
		Title          string            `json:"title"`
		Uploader       string            `json:"uploader"`
		Channel        string            `json:"channel"`
		Duration       float64           `json:"duration"`
		DurationString string            `json:"duration_string"`
		Thumbnail      string            `json:"thumbnail"`
		WebpageURL     string            `json:"webpage_url"`
		Type           string            `json:"_type"`
		PlaylistCount  int               `json:"playlist_count"`
		Entries        []json.RawMessage `json:"entries"`
		Chapters       []Chapter         `json:"chapters"`
		Subtitles      map[string][]any  `json:"subtitles"`
		AutoCaptions   map[string][]any  `json:"automatic_captions"`
		HTTPHeaders    map[string]string `json:"http_headers"`
		Formats        []struct {
			FormatID           string               `json:"format_id"`
			Ext                string               `json:"ext"`
			Resolution         string               `json:"resolution"`
			Width              int                  `json:"width"`
			Height             int                  `json:"height"`
			FPS                float64              `json:"fps"`
			VCodec             string               `json:"vcodec"`
			ACodec             string               `json:"acodec"`
			FormatNote         string               `json:"format_note"`
			Protocol           string               `json:"protocol"`
			Filesize           int64                `json:"filesize"`
			FilesizeApprox     int64                `json:"filesize_approx"`
			TBR                float64              `json:"tbr"`
			ABR                float64              `json:"abr"`
			LanguagePreference int                  `json:"language_preference"`
			URL                string               `json:"url"`
			HTTPHeaders        map[string]string    `json:"http_headers"`
			Rows               int                  `json:"rows"`
			Columns            int                  `json:"columns"`
			Fragments          []StoryboardFragment `json:"fragments"`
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
		url       string
		headers   map[string]string
		abr       float64
		langPref  int
		isDefault bool
		isAAC     bool
		nonDRC    bool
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
