package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

const defaultTailBufferBytes = 64 * 1024

// TailBuffer is a thread-safe bounded ring-like writer that retains the most
// recent maxBytes written without ever blocking or returning an error.
type TailBuffer struct {
	mu       sync.Mutex
	maxBytes int
	buf      []byte
}

// NewTailBuffer constructs a TailBuffer retaining up to maxBytes (defaulting to 64 KiB).
func NewTailBuffer(maxBytes int) *TailBuffer {
	if maxBytes <= 0 {
		maxBytes = defaultTailBufferBytes
	}
	return &TailBuffer{maxBytes: maxBytes}
}

// Write appends p, trimming older bytes if the buffer exceeds maxBytes.
// It always returns len(p), nil so subprocess stderr pipes drain cleanly to EOF.
func (t *TailBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(p) >= t.maxBytes {
		t.buf = append(t.buf[:0], p[len(p)-t.maxBytes:]...)
		return len(p), nil
	}
	total := len(t.buf) + len(p)
	if total > t.maxBytes {
		drop := total - t.maxBytes
		copy(t.buf, t.buf[drop:])
		t.buf = t.buf[:len(t.buf)-drop]
	}
	t.buf = append(t.buf, p...)
	return len(p), nil
}

// String returns the retained tail bytes as a string.
func (t *TailBuffer) String() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// ExtractLastError extracts the most relevant error line from yt-dlp/ffmpeg stderr,
// preferring the final "ERROR:" line over earlier warnings, redacted and truncated
// UTF-8 safely to 220 bytes.
func ExtractLastError(stderr string) string {
	lines := strings.Split(stderr, "\n")
	var lastErr string
	var lastNonEmpty string
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lastNonEmpty = line
		if strings.HasPrefix(line, "ERROR:") || strings.Contains(line, " ERROR: ") {
			lastErr = line
		}
	}
	chosen := lastErr
	if chosen == "" {
		chosen = lastNonEmpty
	}
	if chosen == "" {
		return ""
	}
	return pluginapi.TruncateUTF8(pluginapi.RedactString(chosen), 220)
}

// UniqueOutputPath returns path if it does not exist, or appends _1, _2, ...
// before the file extension so existing files are never silently overwritten.
func UniqueOutputPath(path string) string {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return path
	}
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(path, ext)
	for i := 1; i <= 999; i++ {
		cand := fmt.Sprintf("%s_%d%s", stem, i, ext)
		if _, err := os.Stat(cand); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
	return fmt.Sprintf("%s_%d%s", stem, time.Now().UnixNano(), ext)
}
