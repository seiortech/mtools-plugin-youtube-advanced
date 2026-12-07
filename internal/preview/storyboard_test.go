package preview

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func makeTestSpriteJPEG(t *testing.T, cols, rows, cellW, cellH int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, cols*cellW, rows*cellH))
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			col := color.RGBA{R: uint8(40 + c*60), G: uint8(60 + r*60), B: 120, A: 255}
			for y := r * cellH; y < (r+1)*cellH; y++ {
				for x := c * cellW; x < (c+1)*cellW; x++ {
					img.Set(x, y, col)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestStoryboardBuildSliceAndCleanup(t *testing.T) {
	sprite := makeTestSpriteJPEG(t, 2, 2, 40, 20)
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
			Body:       io.NopCloser(bytes.NewReader(sprite)),
		}, nil
	})}

	dir := t.TempDir()
	stripPath := filepath.Join(dir, "preview_strip.jpg")
	startPath := filepath.Join(dir, "preview_start.jpg")
	keepPath := filepath.Join(dir, "keep_other.jpg")
	if err := os.WriteFile(keepPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	cache := NewStoryboardCache()
	spec := &engine.StoryboardSpec{
		Width:     40,
		Height:    20,
		Rows:      2,
		Columns:   2,
		Fragments: []engine.StoryboardFragment{{URL: "https://example.com/sb.jpg", Duration: 60}},
	}
	if err := cache.LoadAndBuildFilmstrip(t.Context(), client, spec, 60, 8, 50, 25, stripPath); err != nil {
		t.Fatalf("LoadAndBuildFilmstrip failed: %v", err)
	}
	if !cache.HasStoryboard() {
		t.Fatal("expected HasStoryboard to be true")
	}

	f, err := os.Open(stripPath)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 400 || img.Bounds().Dy() != 25 {
		t.Fatalf("unexpected strip size: %dx%d", img.Bounds().Dx(), img.Bounds().Dy())
	}

	if !cache.SliceFrame(30, startPath) {
		t.Fatal("expected SliceFrame to succeed")
	}
	if _, err := os.Stat(startPath); err != nil {
		t.Fatalf("expected start frame file: %v", err)
	}

	CleanupAssets(dir, "preview_")
	if _, err := os.Stat(stripPath); !os.IsNotExist(err) {
		t.Fatal("expected preview_strip.jpg to be cleaned up")
	}
	if _, err := os.Stat(keepPath); err != nil {
		t.Fatal("expected unrelated file to remain")
	}
}

func TestFetchSponsorBlockSegments(t *testing.T) {
	body := `[
		{"category":"sponsor","segment":[10.5, 25.0]},
		{"category":"intro","segment":[-2.0, 5.0]},
		{"category":"outro","segment":[95.0, 120.0]}
	]`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewBufferString(body)),
		}, nil
	})}

	segs, err := FetchSponsorBlockSegments(t.Context(), client, "https://sponsor.example.com/api", "dQw4w9WgXcQ", []string{"sponsor", "intro"}, 100)
	if err != nil {
		t.Fatalf("FetchSponsorBlockSegments failed: %v", err)
	}
	if len(segs) != 3 {
		t.Fatalf("expected 3 segments, got %d", len(segs))
	}
	if segs[1].Start != 0 || segs[2].End != 100 {
		t.Fatalf("expected segments clamped to [0, duration], got %+v", segs)
	}
}

func TestDownloadThumbnailPNGAndWebPFallback(t *testing.T) {
	pngImg := image.NewRGBA(image.Rect(0, 0, 16, 9))
	for y := 0; y < 9; y++ {
		for x := 0; x < 16; x++ {
			pngImg.Set(x, y, color.RGBA{R: 74, G: 93, B: 69, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := encodeTestPNG(&pngBuf, pngImg); err != nil {
		t.Fatal(err)
	}
	jpgBytes := makeTestSpriteJPEG(t, 1, 1, 32, 18)

	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".png"):
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(pngBuf.Bytes()))}, nil
		case strings.Contains(r.URL.Path, "/vi_webp/"):
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader([]byte("RIFFWEBP")))}, nil
		case strings.Contains(r.URL.Path, "/vi/") && strings.HasSuffix(r.URL.Path, ".jpg"):
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(jpgBytes))}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
	})}

	dir := t.TempDir()
	pngOut := filepath.Join(dir, "thumb_png.jpg")
	if err := DownloadThumbnail(t.Context(), client, "https://example.com/thumb.png", pngOut); err != nil {
		t.Fatalf("DownloadThumbnail PNG failed: %v", err)
	}
	if _, err := os.Stat(pngOut); err != nil {
		t.Fatalf("expected PNG thumbnail converted to JPEG: %v", err)
	}

	webpOut := filepath.Join(dir, "thumb_webp.jpg")
	if err := DownloadThumbnail(t.Context(), client, "https://i.ytimg.com/vi_webp/dQw4w9WgXcQ/maxresdefault.webp", webpOut); err != nil {
		t.Fatalf("DownloadThumbnail WebP fallback failed: %v", err)
	}
	if _, err := os.Stat(webpOut); err != nil {
		t.Fatalf("expected WebP fallback JPEG: %v", err)
	}
}

func encodeTestPNG(w io.Writer, img image.Image) error {
	return png.Encode(w, img)
}

func TestStoryboardWebPAndHeaders(t *testing.T) {
	// Minimal valid 1x1 lossless WebP (VP8L) image.
	webp1x1 := []byte{
		'R', 'I', 'F', 'F', 0x1a, 0x00, 0x00, 0x00,
		'W', 'E', 'B', 'P', 'V', 'P', '8', 'L',
		0x0d, 0x00, 0x00, 0x00, 0x2f, 0x00, 0x00, 0x00,
		0x10, 0x88, 0x88, 0x08, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00,
	}

	var gotUA, gotReferer string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotUA = r.Header.Get("User-Agent")
		gotReferer = r.Header.Get("Referer")
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(webp1x1)),
		}, nil
	})}

	dir := t.TempDir()
	stripPath := filepath.Join(dir, "webp_strip.jpg")
	spec := &engine.StoryboardSpec{
		Width:   1,
		Height:  1,
		Rows:    1,
		Columns: 1,
		Fragments: []engine.StoryboardFragment{
			{URL: "https://i.ytimg.com/sb/test/M0.webp", Duration: 10},
		},
		HTTPHeaders: map[string]string{
			"User-Agent": "yt-dlp/test-agent",
			"Referer":    "https://www.youtube.com/",
		},
	}

	cache := NewStoryboardCache()
	if err := cache.LoadAndBuildFilmstrip(t.Context(), client, spec, 10, 4, 32, 18, stripPath); err != nil {
		t.Fatalf("LoadAndBuildFilmstrip WebP failed: %v", err)
	}
	if gotUA != "yt-dlp/test-agent" || gotReferer != "https://www.youtube.com/" {
		t.Fatalf("expected forwarded headers, got UA=%q Referer=%q", gotUA, gotReferer)
	}
	if _, err := os.Stat(stripPath); err != nil {
		t.Fatalf("expected strip file written: %v", err)
	}
}
