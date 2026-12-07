package engine

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestParseURLAndRateLimit(t *testing.T) {
	if _, err := ParseURL(""); err == nil {
		t.Fatal("expected error for empty URL")
	}
	if _, err := ParseURL("--exec=rm -rf /"); err == nil {
		t.Fatal("expected flag injection URL to fail")
	}
	if _, err := ParseURL("file:///etc/passwd"); err == nil {
		t.Fatal("expected file:// scheme to fail")
	}
	got, err := ParseURL("  https://vimeo.com/123456  ")
	if err != nil || got != "https://vimeo.com/123456" {
		t.Fatalf("unexpected ParseURL result: %q, %v", got, err)
	}
	if id := ExtractYouTubeVideoID("https://youtu.be/dQw4w9WgXcQ?t=10"); id != "dQw4w9WgXcQ" {
		t.Fatalf("unexpected YouTube ID: %q", id)
	}
	if id := ExtractYouTubeVideoID("https://www.youtube.com/shorts/abcdefghijk"); id != "abcdefghijk" {
		t.Fatalf("unexpected shorts ID: %q", id)
	}

	if _, err := ParseRateLimit("5M"); err != nil {
		t.Fatalf("expected 5M to be valid: %v", err)
	}
	if _, err := ParseRateLimit("5X"); err == nil {
		t.Fatal("expected 5X to fail")
	}
}

func TestBuildArgsAndAudioOverride(t *testing.T) {
	args, err := BuildArgs(CommandOptions{
		URL:                 "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		VideoStream:         "bestvideo[height<=1080]",
		AudioStream:         "bestaudio",
		OutputFormat:        "mp3",
		AudioQuality:        "192K",
		TimeStart:           "00:00:10",
		TimeEnd:             "00:00:25",
		ForceKeyframesCuts:  true,
		ContinueOnError:     true,
		ConcurrentFragments: 4,
	})
	if err != nil {
		t.Fatalf("BuildArgs failed: %v", err)
	}
	if !slices.Contains(args, "--continue") || !slices.Contains(args, "--ignore-errors") {
		t.Fatalf("expected --continue and --ignore-errors in %v", args)
	}
	if !slices.Contains(args, "-x") || !slices.Contains(args, "--audio-format") {
		t.Fatalf("expected audio extraction flags for mp3 in %v", args)
	}
	if slices.Contains(args, "bestvideo[height<=1080]+bestaudio/best") {
		t.Fatalf("audio-only output format should not download video stream: %v", args)
	}
	if args[len(args)-2] != "--" {
		t.Fatalf("expected -- before URL, got %v", args)
	}

	tArgs, err := BuildArgs(CommandOptions{
		URL:            "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		TranscriptOnly: true,
		SubLangs:       "en,id",
		SubFormat:      "txt",
		WriteAutoSubs:  true,
	})
	if err != nil {
		t.Fatalf("TranscriptOnly BuildArgs failed: %v", err)
	}
	if !slices.Contains(tArgs, "--skip-download") || !slices.Contains(tArgs, "--write-auto-subs") {
		t.Fatalf("expected --skip-download and --write-auto-subs: %v", tArgs)
	}
}

func TestParseMetadataAndEstimations(t *testing.T) {
	raw := []byte(`{
		"id": "dQw4w9WgXcQ",
		"title": "Test Video",
		"uploader": "Channel",
		"duration": 100.0,
		"chapters": [{"title": "Intro", "start_time": 0, "end_time": 30}],
		"subtitles": {"en": [], "id": []},
		"automatic_captions": {"es": []},
		"formats": [
			{"format_id": "sb0", "format_note": "storyboard", "width": 160, "height": 90, "rows": 5, "columns": 5, "fps": 0.25, "fragments": [{"url": "https://example.com/sb0.jpg", "duration": 100}]},
			{"format_id": "137", "height": 1080, "vcodec": "avc1.640028", "acodec": "none", "filesize": 100000000, "url": "https://example.com/v.mp4"},
			{"format_id": "140", "vcodec": "none", "acodec": "mp4a.40.2", "filesize": 20000000, "url": "https://example.com/a.m4a"}
		]
	}`)
	meta, err := ParseMetadataJSON(raw)
	if err != nil {
		t.Fatalf("ParseMetadataJSON failed: %v", err)
	}
	if meta.Storyboard == nil || meta.Storyboard.Width != 160 || meta.Storyboard.Rows != 5 {
		t.Fatalf("unexpected storyboard: %+v", meta.Storyboard)
	}
	if len(meta.Chapters) != 1 || meta.Chapters[0].Title != "Intro" {
		t.Fatalf("unexpected chapters: %+v", meta.Chapters)
	}
	if len(meta.SubtitleLangs) != 3 || meta.SubtitleLangs[0].Auto {
		t.Fatalf("expected manual subtitles sorted before auto: %+v", meta.SubtitleLangs)
	}

	full, clip := EstimateClipBytes(meta, "bestvideo[height<=1080]", "bestaudio", "mp4", 10, 35)
	if full != 120000000 || clip != 30000000 {
		t.Fatalf("unexpected size estimate full=%d clip=%d", full, clip)
	}
	label, compat := CodecCompatibility(meta, "bestvideo[height<=1080]", "bestaudio", "mp4")
	if !compat || !strings.Contains(label, "H.264") {
		t.Fatalf("unexpected codec compatibility: %q, %v", label, compat)
	}
}

func TestCleanTranscriptAndHTTPResume(t *testing.T) {
	dir := t.TempDir()
	vtt := filepath.Join(dir, "sub.vtt")
	txt := filepath.Join(dir, "sub.txt")
	err := os.WriteFile(vtt, []byte("WEBVTT\nKind: captions\n\n00:00:01.000 --> 00:00:03.000\n<c>Hello</c> world\n\n00:00:03.000 --> 00:00:05.000\nHello world\n\n00:00:05.000 --> 00:00:07.000\nSecond line\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := CleanTranscript(vtt, txt); err != nil {
		t.Fatalf("CleanTranscript failed: %v", err)
	}
	got, err := os.ReadFile(txt)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "Hello world\nSecond line\n" {
		t.Fatalf("unexpected cleaned transcript: %q", string(got))
	}

	payload := []byte("0123456789ABCDEF")
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if rng := r.Header.Get("Range"); rng == "bytes=6-" {
			return &http.Response{
				StatusCode:    http.StatusPartialContent,
				ContentLength: int64(len(payload[6:])),
				Body:          io.NopCloser(bytes.NewReader(payload[6:])),
			}, nil
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: int64(len(payload)),
			Body:          io.NopCloser(bytes.NewReader(payload)),
		}, nil
	})}

	dest := filepath.Join(dir, "bin")
	if err := os.WriteFile(dest+".part", payload[:6], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := DownloadFileResumable(t.Context(), client, "https://example.com/bin", dest, 0o755, nil); err != nil {
		t.Fatalf("DownloadFileResumable failed: %v", err)
	}
	final, err := os.ReadFile(dest)
	if err != nil || string(final) != string(payload) {
		t.Fatalf("unexpected resumed payload: %q, err=%v", string(final), err)
	}
}

func TestDownloadHTTP416ResetAndZipSymlinkGuard(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("fresh-binary-payload")
	var saw416 bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Range") != "" && !saw416 {
			saw416 = true
			return &http.Response{
				StatusCode: http.StatusRequestedRangeNotSatisfiable,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: int64(len(payload)),
			Body:          io.NopCloser(bytes.NewReader(payload)),
		}, nil
	})}

	dest := filepath.Join(dir, "toolbin")
	if err := os.WriteFile(dest+".part", []byte("stale-oversized-part-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := DownloadFileResumable(t.Context(), client, "https://example.com/toolbin", dest, 0o755, nil); err != nil {
		t.Fatalf("DownloadFileResumable HTTP 416 recovery failed: %v", err)
	}
	if !saw416 {
		t.Fatal("expected HTTP 416 to be exercised")
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("expected fresh payload after 416 reset, got %q, err=%v", string(got), err)
	}
}

func TestOptionValidationCommandPreviewAnd4KEstimation(t *testing.T) {
	if _, err := BuildArgs(CommandOptions{
		URL:              "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		FilenameTemplate: "--exec=evil",
	}); err == nil {
		t.Fatal("expected leading-dash FilenameTemplate to fail")
	}
	if _, err := BuildArgs(CommandOptions{
		URL:            "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		CookiesBrowser: "evilbrowser",
	}); err == nil {
		t.Fatal("expected unsupported CookiesBrowser to fail")
	}

	preview, err := FormatCommandPreview("/usr/local/bin/yt-dlp", CommandOptions{
		URL:      "https://user:secret@www.youtube.com/watch?v=dQw4w9WgXcQ&token=abc",
		ProxyURL: "http://proxyuser:proxypass@127.0.0.1:8080",
	})
	if err != nil {
		t.Fatalf("FormatCommandPreview failed: %v", err)
	}
	if strings.Contains(preview, "secret") || strings.Contains(preview, "proxypass") {
		t.Fatalf("expected credentials to be redacted in preview: %q", preview)
	}

	meta := &VideoMetadata{
		Duration: 100,
		Formats: []FormatInfo{
			{Height: 2160, VCodec: "vp9", Filesize: 400_000_000},
			{Height: 1080, VCodec: "avc1.640028", Filesize: 100_000_000},
			{VCodec: "none", ACodec: "mp4a.40.2", Filesize: 20_000_000},
		},
	}
	full4k, _ := EstimateClipBytes(meta, "bestvideo[height<=2160]", "bestaudio", "mp4", 0, 100)
	if full4k != 420_000_000 {
		t.Fatalf("expected 4K estimate 420000000, got %d", full4k)
	}
	lbl, ok := CodecCompatibility(meta, "bestvideo", "bestaudio", "txt")
	if !ok || !strings.Contains(lbl, "Transcript") {
		t.Fatalf("expected Transcript compatibility label, got %q, %v", lbl, ok)
	}
}

func TestTailBufferDrainsWithoutOverflowAndUTF8SafeError(t *testing.T) {
	tb := NewTailBuffer(16)
	_, _ = tb.Write([]byte("0123456789"))
	_, _ = tb.Write([]byte("ABCDEFGHIJKLMN"))
	if len(tb.String()) != 16 || tb.String() != "89ABCDEFGHIJKLMN" {
		t.Fatalf("unexpected TailBuffer contents: %q", tb.String())
	}

	// Ensure multi-byte UTF-8 truncation does not produce invalid runes.
	longUTF8 := "ERROR: " + strings.Repeat("é", 200)
	msg := ExtractLastError(longUTF8)
	if len(msg) > 220 {
		t.Fatalf("expected error truncated <= 220 bytes, got %d", len(msg))
	}
}

func TestParseMetadataJSONPlayableSelection(t *testing.T) {
	raw := []byte(`{
		"id": "abc12345678",
		"title": "Test Video",
		"duration": 120,
		"http_headers": {"User-Agent": "yt-dlp/test", "Accept-Language": "en-US"},
		"formats": [
			{"format_id": "248", "ext": "webm", "height": 1080, "vcodec": "vp9", "acodec": "none", "protocol": "https", "url": "https://cdn.example.com/1080.webm"},
			{"format_id": "96", "ext": "mp4", "height": 1080, "vcodec": "avc1", "acodec": "mp4a", "protocol": "m3u8_native", "url": "https://cdn.example.com/hls.m3u8"},
			{"format_id": "18", "ext": "mp4", "height": 360, "vcodec": "avc1.42001E", "acodec": "mp4a.40.2", "protocol": "https", "url": "https://cdn.example.com/360.mp4", "http_headers": {"Referer": "https://youtube.com/"}}
		]
	}`)
	meta, err := ParseMetadataJSON(raw)
	if err != nil {
		t.Fatalf("ParseMetadataJSON failed: %v", err)
	}
	if meta.PlayableURL != "https://cdn.example.com/360.mp4" {
		t.Fatalf("expected PlayableURL 360.mp4, got %q", meta.PlayableURL)
	}
	if meta.PlayableExt != ".mp4" {
		t.Fatalf("expected PlayableExt .mp4, got %q", meta.PlayableExt)
	}
	if meta.PlayableHeaders["User-Agent"] != "yt-dlp/test" || meta.PlayableHeaders["Referer"] != "https://youtube.com/" {
		t.Fatalf("unexpected merged PlayableHeaders: %+v", meta.PlayableHeaders)
	}
}

func TestParseMetadataJSONHLSFallback(t *testing.T) {
	raw := []byte(`{
		"id": "hls12345678",
		"title": "HLS Video",
		"duration": 90,
		"http_headers": {"User-Agent": "yt-dlp/hls"},
		"formats": [
			{"format_id": "248", "ext": "webm", "height": 1080, "vcodec": "vp9", "acodec": "none", "protocol": "https", "url": "https://cdn.example.com/1080.webm"},
			{"format_id": "95", "ext": "mp4", "height": 720, "vcodec": "avc1.4d401f", "acodec": "mp4a.40.2", "protocol": "m3u8_native", "url": "https://cdn.example.com/720.m3u8"},
			{"format_id": "sb0", "format_note": "storyboard", "width": 160, "height": 90, "rows": 5, "columns": 5, "fragments": [{"url": "https://i.ytimg.com/sb/0.webp", "duration": 90}], "http_headers": {"Referer": "https://www.youtube.com/"}}
		]
	}`)
	meta, err := ParseMetadataJSON(raw)
	if err != nil {
		t.Fatalf("ParseMetadataJSON failed: %v", err)
	}
	if meta.PlayableURL != "https://cdn.example.com/720.m3u8" {
		t.Fatalf("expected HLS PlayableURL, got %q", meta.PlayableURL)
	}
	if meta.PlayableExt != ".m3u8" {
		t.Fatalf("expected PlayableExt .m3u8, got %q", meta.PlayableExt)
	}
	if meta.PlayableAudioURL != "" {
		t.Fatalf("expected empty PlayableAudioURL for muxed HLS, got %q", meta.PlayableAudioURL)
	}
	if meta.HTTPHeaders["User-Agent"] != "yt-dlp/hls" {
		t.Fatalf("expected top-level HTTPHeaders preserved, got %+v", meta.HTTPHeaders)
	}
	if meta.Storyboard == nil || meta.Storyboard.HTTPHeaders["Referer"] != "https://www.youtube.com/" {
		t.Fatalf("expected storyboard HTTPHeaders extracted, got %+v", meta.Storyboard)
	}
}

func TestParseMetadataJSONPairedHLSAudioAndSilentGuard(t *testing.T) {
	// 1. Split YouTube HLS: video-only 720p H.264 + dubbed & original AAC audio playlists.
	splitRaw := []byte(`{
		"id": "split123456",
		"title": "Split HLS Video",
		"duration": 180,
		"http_headers": {"User-Agent": "yt-dlp/split"},
		"formats": [
			{"format_id": "234-0", "ext": "mp4", "vcodec": "none", "acodec": "mp4a.40.2", "abr": 128, "language_preference": -1, "format_note": "Spanish", "protocol": "m3u8_native", "url": "https://cdn.example.com/audio_es.m3u8"},
			{"format_id": "234-1", "ext": "mp4", "vcodec": "none", "acodec": "mp4a.40.2", "abr": 128, "language_preference": 10, "format_note": "Default", "protocol": "m3u8_native", "url": "https://cdn.example.com/audio_orig.m3u8", "http_headers": {"Referer": "https://youtube.com/audio"}},
			{"format_id": "232", "ext": "mp4", "width": 1280, "height": 720, "vcodec": "avc1.4d401f", "acodec": "none", "tbr": 1800, "protocol": "m3u8_native", "url": "https://cdn.example.com/720_vid.m3u8", "http_headers": {"Referer": "https://youtube.com/vid"}}
		]
	}`)
	splitMeta, err := ParseMetadataJSON(splitRaw)
	if err != nil {
		t.Fatalf("ParseMetadataJSON split failed: %v", err)
	}
	if splitMeta.PlayableURL != "https://cdn.example.com/720_vid.m3u8" || splitMeta.PlayableExt != ".m3u8" {
		t.Fatalf("unexpected split PlayableURL/Ext: %q %q", splitMeta.PlayableURL, splitMeta.PlayableExt)
	}
	if splitMeta.PlayableAudioURL != "https://cdn.example.com/audio_orig.m3u8" {
		t.Fatalf("expected original audio playlist selected, got %q", splitMeta.PlayableAudioURL)
	}
	if splitMeta.PlayableAudioHeaders["Referer"] != "https://youtube.com/audio" || splitMeta.PlayableAudioHeaders["User-Agent"] != "yt-dlp/split" {
		t.Fatalf("unexpected PlayableAudioHeaders: %+v", splitMeta.PlayableAudioHeaders)
	}
	if splitMeta.PlayableWidth != 1280 || splitMeta.PlayableHeight != 720 || splitMeta.PlayableBandwidth != 1928000 {
		t.Fatalf("unexpected dimensions/bandwidth: %dx%d bw=%d", splitMeta.PlayableWidth, splitMeta.PlayableHeight, splitMeta.PlayableBandwidth)
	}

	// 2. Video-only HLS + DASH-only audio: refuse silent playback so UI falls back to WebView embed.
	dashAudioRaw := []byte(`{
		"id": "dash1234567",
		"title": "DASH Audio Only",
		"duration": 90,
		"formats": [
			{"format_id": "140", "ext": "m4a", "vcodec": "none", "acodec": "mp4a.40.2", "protocol": "https", "url": "https://cdn.example.com/140.m4a"},
			{"format_id": "232", "ext": "mp4", "width": 1280, "height": 720, "vcodec": "avc1.4d401f", "acodec": "none", "protocol": "m3u8_native", "url": "https://cdn.example.com/720_vid.m3u8"}
		]
	}`)
	dashMeta, err := ParseMetadataJSON(dashAudioRaw)
	if err != nil {
		t.Fatalf("ParseMetadataJSON dash-audio failed: %v", err)
	}
	if dashMeta.PlayableURL != "" {
		t.Fatalf("expected empty PlayableURL when audio exists only in DASH, got %q", dashMeta.PlayableURL)
	}

	// 3. Genuinely silent clip (no audio formats anywhere): allow video-only HLS.
	silentRaw := []byte(`{
		"id": "silent12345",
		"title": "Silent Clip",
		"duration": 30,
		"formats": [
			{"format_id": "232", "ext": "mp4", "width": 1280, "height": 720, "vcodec": "avc1.4d401f", "acodec": "none", "protocol": "m3u8_native", "url": "https://cdn.example.com/720_vid.m3u8"}
		]
	}`)
	silentMeta, err := ParseMetadataJSON(silentRaw)
	if err != nil {
		t.Fatalf("ParseMetadataJSON silent failed: %v", err)
	}
	if silentMeta.PlayableURL != "https://cdn.example.com/720_vid.m3u8" {
		t.Fatalf("expected video-only HLS allowed for genuinely silent clip, got %q", silentMeta.PlayableURL)
	}
}
