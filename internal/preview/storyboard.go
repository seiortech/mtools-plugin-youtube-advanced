package preview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	maxStoryboardSheets = 6
	maxSheetBytes       = 4 * 1024 * 1024
)

var (
	ErrStoryboardUnavailable = errors.New("storyboard frames unavailable")
	ErrFrameGrabFailed       = errors.New("ffmpeg frame capture failed")
)

var previewHTTP = &http.Client{
	Timeout: 20 * time.Second,
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   6,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	},
}

// StoryboardCache holds decoded storyboard sprite sheets for the active video
// so dragging or typing timestamps slices Start/End frames in <5 ms.
type StoryboardCache struct {
	mu     sync.RWMutex
	spec   *engine.StoryboardSpec
	dur    float64
	sheets map[int]image.Image
}

func NewStoryboardCache() *StoryboardCache {
	return &StoryboardCache{
		sheets: make(map[int]image.Image),
	}
}

func (c *StoryboardCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.spec = nil
	c.dur = 0
	c.sheets = make(map[int]image.Image)
}

func (c *StoryboardCache) HasStoryboard() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.spec != nil && len(c.sheets) > 0
}

// LoadAndBuildFilmstrip fetches evenly spaced storyboard sprite sheets, builds a
// single horizontal filmstrip JPEG at outPath, and caches the decoded sheets.
func (c *StoryboardCache) LoadAndBuildFilmstrip(
	ctx context.Context,
	client *http.Client,
	spec *engine.StoryboardSpec,
	duration float64,
	numTiles int,
	tileW, tileH int,
	outPath string,
) error {
	if spec == nil || len(spec.Fragments) == 0 || spec.Rows <= 0 || spec.Columns <= 0 || spec.Width <= 0 || spec.Height <= 0 {
		return ErrStoryboardUnavailable
	}
	if client == nil {
		client = previewHTTP
	}
	if numTiles <= 0 {
		numTiles = 10
	}
	if tileW <= 0 {
		tileW = 120
	}
	if tileH <= 0 {
		tileH = 68
	}

	c.Clear()
	log := pluginapi.LoggerFromContext(ctx).With("component", "preview")
	started := time.Now()

	// Pick up to maxStoryboardSheets evenly spaced fragment sheets and fetch in parallel.
	indices := pickSheetIndices(len(spec.Fragments), maxStoryboardSheets)
	sheets := make(map[int]image.Image, len(indices))
	var sheetsMu sync.Mutex
	var firstErr string

	jobs := make(chan int, len(indices))
	for _, idx := range indices {
		jobs <- idx
	}
	close(jobs)

	workerCount := 4
	if len(indices) < workerCount {
		workerCount = len(indices)
	}
	var wg sync.WaitGroup
	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				img, err := fetchImage(ctx, client, spec.Fragments[idx].URL, spec.HTTPHeaders)
				if err != nil {
					log.Debug("storyboard sheet fetch failed", "sheet", idx, "err", pluginapi.RedactString(err.Error()))
					sheetsMu.Lock()
					if firstErr == "" {
						firstErr = err.Error()
					}
					sheetsMu.Unlock()
					continue
				}
				sheetsMu.Lock()
				sheets[idx] = img
				sheetsMu.Unlock()
			}
		}()
	}
	wg.Wait()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(sheets) == 0 {
		log.Warn("storyboard sheets unavailable", "requested", len(indices), "first_err", pluginapi.RedactString(firstErr))
		return ErrStoryboardUnavailable
	}

	c.mu.Lock()
	c.spec = spec
	c.dur = duration
	c.sheets = sheets
	c.mu.Unlock()

	strip := image.NewRGBA(image.Rect(0, 0, numTiles*tileW, tileH))
	for i := 0; i < numTiles; i++ {
		var sec float64
		if duration > 0 && numTiles > 1 {
			sec = (float64(i) + 0.5) * duration / float64(numTiles)
		}
		tile, ok := c.extractFrameImage(sec)
		if !ok {
			continue
		}
		dstRect := image.Rect(i*tileW, 0, (i+1)*tileW, tileH)
		drawScaledBilinear(strip, dstRect, tile)
	}

	if err := writeJPEGAtomic(outPath, strip, 86); err != nil {
		return err
	}
	log.Info("storyboard filmstrip built",
		"sheets_ok", len(sheets),
		"sheets_req", len(indices),
		"tiles", numTiles,
		"duration_ms", time.Since(started).Milliseconds(),
	)
	return nil
}

// SliceFrame writes the closest storyboard frame at sec to outPath in <5 ms.
func (c *StoryboardCache) SliceFrame(sec float64, outPath string) bool {
	tile, ok := c.extractFrameImage(sec)
	if !ok {
		return false
	}
	return writeJPEGAtomic(outPath, tile, 86) == nil
}

func (c *StoryboardCache) extractFrameImage(sec float64) (image.Image, bool) {
	c.mu.RLock()
	spec := c.spec
	dur := c.dur
	sheets := c.sheets
	c.mu.RUnlock()

	if spec == nil || len(sheets) == 0 {
		return nil, false
	}
	if sec < 0 {
		sec = 0
	}
	if dur > 0 && sec > dur {
		sec = dur
	}

	perSheet := spec.Rows * spec.Columns
	if perSheet <= 0 {
		return nil, false
	}

	totalFrames := len(spec.Fragments) * perSheet
	var frameIdx int
	if dur > 0 {
		frameIdx = int((sec / dur) * float64(totalFrames-1))
	} else if spec.FPS > 0 {
		frameIdx = int(sec * spec.FPS)
	}
	if frameIdx < 0 {
		frameIdx = 0
	}
	if frameIdx >= totalFrames {
		frameIdx = totalFrames - 1
	}

	sheetIdx := frameIdx / perSheet
	localIdx := frameIdx % perSheet
	sheet, ok := sheets[sheetIdx]
	if !ok {
		// Fall back to nearest cached sheet.
		sheet = nearestSheet(sheets, sheetIdx)
		if sheet == nil {
			return nil, false
		}
	}

	row := localIdx / spec.Columns
	col := localIdx % spec.Columns
	sx := col * spec.Width
	sy := row * spec.Height
	b := sheet.Bounds()
	rect := image.Rect(b.Min.X+sx, b.Min.Y+sy, b.Min.X+sx+spec.Width, b.Min.Y+sy+spec.Height).Intersect(b)
	if rect.Empty() {
		return nil, false
	}
	dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(dst, dst.Bounds(), sheet, rect.Min, draw.Src)
	return dst, true
}

func pickSheetIndices(total, limit int) []int {
	if total <= limit {
		out := make([]int, total)
		for i := 0; i < total; i++ {
			out[i] = i
		}
		return out
	}
	out := make([]int, 0, limit)
	for i := 0; i < limit; i++ {
		idx := i * (total - 1) / (limit - 1)
		out = append(out, idx)
	}
	return out
}

func nearestSheet(sheets map[int]image.Image, target int) image.Image {
	var bestImg image.Image
	bestDist := 1 << 30
	for k, img := range sheets {
		d := k - target
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			bestDist = d
			bestImg = img
		}
	}
	return bestImg
}

func fetchImage(ctx context.Context, client *http.Client, rawURL string, headers map[string]string) (image.Image, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range cloneSafeHeaders(headers) {
		req.Header.Set(k, v)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "image/webp,image/jpeg,image/png,*/*;q=0.8")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSheetBytes))
	if err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

func drawScaledBilinear(dst *image.RGBA, dstRect image.Rectangle, src image.Image) {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := dstRect.Dx(), dstRect.Dy()
	if sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0 {
		return
	}
	// Center-crop cover fit so 16:9 / 4:3 frames fill the filmstrip tile without distortion.
	srcRatio := float64(sw) / float64(sh)
	dstRatio := float64(dw) / float64(dh)
	cropW, cropH := float64(sw), float64(sh)
	cropX, cropY := float64(sb.Min.X), float64(sb.Min.Y)
	if srcRatio > dstRatio {
		cropW = cropH * dstRatio
		cropX += (float64(sw) - cropW) / 2
	} else if srcRatio < dstRatio {
		cropH = cropW / dstRatio
		cropY += (float64(sh) - cropH) / 2
	}

	for y := 0; y < dh; y++ {
		fy := cropY + (float64(y)+0.5)*cropH/float64(dh) - 0.5
		if fy < float64(sb.Min.Y) {
			fy = float64(sb.Min.Y)
		}
		if fy > float64(sb.Max.Y-1) {
			fy = float64(sb.Max.Y - 1)
		}
		y0 := int(fy)
		y1 := y0 + 1
		if y1 >= sb.Max.Y {
			y1 = sb.Max.Y - 1
		}
		wy := fy - float64(y0)

		for x := 0; x < dw; x++ {
			fx := cropX + (float64(x)+0.5)*cropW/float64(dw) - 0.5
			if fx < float64(sb.Min.X) {
				fx = float64(sb.Min.X)
			}
			if fx > float64(sb.Max.X-1) {
				fx = float64(sb.Max.X - 1)
			}
			x0 := int(fx)
			x1 := x0 + 1
			if x1 >= sb.Max.X {
				x1 = sb.Max.X - 1
			}
			wx := fx - float64(x0)

			r00, g00, b00, a00 := src.At(x0, y0).RGBA()
			r10, g10, b10, a10 := src.At(x1, y0).RGBA()
			r01, g01, b01, a01 := src.At(x0, y1).RGBA()
			r11, g11, b11, a11 := src.At(x1, y1).RGBA()

			w00 := (1 - wx) * (1 - wy)
			w10 := wx * (1 - wy)
			w01 := (1 - wx) * wy
			w11 := wx * wy

			r := uint8((float64(r00)*w00 + float64(r10)*w10 + float64(r01)*w01 + float64(r11)*w11) / 257.0)
			g := uint8((float64(g00)*w00 + float64(g10)*w10 + float64(g01)*w01 + float64(g11)*w11) / 257.0)
			b := uint8((float64(b00)*w00 + float64(b10)*w10 + float64(b01)*w01 + float64(b11)*w11) / 257.0)
			a := uint8((float64(a00)*w00 + float64(a10)*w10 + float64(a01)*w01 + float64(a11)*w11) / 257.0)

			dst.SetRGBA(dstRect.Min.X+x, dstRect.Min.Y+y, color.RGBA{R: r, G: g, B: b, A: a})
		}
	}
}

func writeJPEGAtomic(outPath string, img image.Image, quality int) error {
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	tmp := outPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	encErr := jpeg.Encode(f, img, &jpeg.Options{Quality: quality})
	closeErr := f.Close()
	if encErr != nil {
		_ = os.Remove(tmp)
		return encErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	return os.Rename(tmp, outPath)
}

// DownloadThumbnail fetches a video's thumbnail image (JPEG/PNG/WebP, with YouTube WebP→JPEG fallback) into outPath.
func DownloadThumbnail(ctx context.Context, client *http.Client, thumbURL, outPath string) error {
	return DownloadThumbnailWithHeaders(ctx, client, thumbURL, nil, outPath)
}

// DownloadThumbnailWithHeaders fetches a video's thumbnail image with optional HTTP headers into outPath.
func DownloadThumbnailWithHeaders(ctx context.Context, client *http.Client, thumbURL string, headers map[string]string, outPath string) error {
	if strings.TrimSpace(thumbURL) == "" {
		return ErrStoryboardUnavailable
	}
	if client == nil {
		client = previewHTTP
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "preview")
	img, err := fetchImage(ctx, client, thumbURL, headers)
	if err != nil {
		if fb := youtubeWebPToJPEG(thumbURL); fb != "" {
			log.Debug("retrying thumbnail with JPEG fallback")
			img, err = fetchImage(ctx, client, fb, headers)
		}
	}
	if err != nil {
		log.Debug("thumbnail download failed", "err", pluginapi.RedactString(err.Error()))
		return err
	}
	return writeJPEGAtomic(outPath, img, 86)
}

func youtubeWebPToJPEG(raw string) string {
	lower := strings.ToLower(raw)
	if !strings.Contains(lower, "vi_webp/") && !strings.Contains(lower, ".webp") {
		return ""
	}
	out := strings.Replace(raw, "/vi_webp/", "/vi/", 1)
	if idx := strings.Index(strings.ToLower(out), ".webp"); idx >= 0 {
		out = out[:idx] + ".jpg" + out[idx+5:]
	}
	if out == raw {
		return ""
	}
	return out
}

// GrabFrameFFmpeg captures a single scaled JPEG frame from streamURL at sec using ffmpeg.
func GrabFrameFFmpeg(ctx context.Context, ffmpegBin, streamURL string, sec float64, outPath string) error {
	if strings.TrimSpace(ffmpegBin) == "" {
		return engine.ErrMissingFFmpeg
	}
	if strings.TrimSpace(streamURL) == "" {
		return ErrFrameGrabFailed
	}
	if sec < 0 {
		sec = 0
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "preview")
	tmp := outPath + ".tmp.jpg"
	args := []string{
		"-y",
		"-ss", fmt.Sprintf("%.3f", sec),
		"-i", streamURL,
		"-frames:v", "1",
		"-vf", "scale=320:-1",
		"-q:v", "4",
		tmp,
	}
	cmd := exec.CommandContext(tctx, ffmpegBin, args...)
	engine.PrepareCommand(cmd)
	stderrTail := engine.NewTailBuffer(32 * 1024)
	cmd.Stderr = stderrTail
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmp)
		msg := engine.ExtractLastError(stderrTail.String())
		if msg == "" {
			msg = pluginapi.RedactString(err.Error())
		}
		log.Warn("ffmpeg frame grab failed", "sec", fmt.Sprintf("%.2f", sec), "stderr_tail", msg)
		return fmt.Errorf("%w: %s", ErrFrameGrabFailed, msg)
	}
	return os.Rename(tmp, outPath)
}

// SaveHDFrame extracts a full-resolution PNG/JPG frame at sec atomically into outPath.
func SaveHDFrame(ctx context.Context, ffmpegBin, streamURL string, sec float64, outPath string) error {
	if strings.TrimSpace(ffmpegBin) == "" {
		return engine.ErrMissingFFmpeg
	}
	if strings.TrimSpace(streamURL) == "" {
		return ErrFrameGrabFailed
	}
	if sec < 0 {
		sec = 0
	}
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	dir := filepath.Dir(outPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "preview")
	started := time.Now()
	ext := filepath.Ext(outPath)
	if ext == "" {
		ext = ".png"
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".hd_%d%s", time.Now().UnixNano(), ext))
	args := []string{
		"-y",
		"-ss", fmt.Sprintf("%.3f", sec),
		"-i", streamURL,
		"-frames:v", "1",
		"-q:v", "2",
		tmp,
	}
	cmd := exec.CommandContext(tctx, ffmpegBin, args...)
	engine.PrepareCommand(cmd)
	stderrTail := engine.NewTailBuffer(32 * 1024)
	cmd.Stderr = stderrTail
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmp)
		msg := engine.ExtractLastError(stderrTail.String())
		if msg == "" {
			msg = pluginapi.RedactString(err.Error())
		}
		log.Error("HD frame snapshot failed", "sec", fmt.Sprintf("%.2f", sec), "stderr_tail", msg)
		return fmt.Errorf("%w: %s", ErrFrameGrabFailed, msg)
	}
	if err := os.Rename(tmp, outPath); err != nil {
		_ = os.Remove(tmp)
		log.Error("HD frame snapshot rename failed", "file", filepath.Base(outPath), "err", pluginapi.RedactString(err.Error()))
		return err
	}
	log.Info("HD frame snapshot saved", "file", filepath.Base(outPath), "duration_ms", time.Since(started).Milliseconds())
	return nil
}

// CleanupAssets removes temporary preview assets matching prefix inside assetsDir.
func CleanupAssets(assetsDir, prefix string) {
	if strings.TrimSpace(assetsDir) == "" {
		return
	}
	entries, err := os.ReadDir(assetsDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if prefix == "" || strings.HasPrefix(e.Name(), prefix) {
			_ = os.Remove(filepath.Join(assetsDir, e.Name()))
		}
	}
}
