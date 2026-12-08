package engine

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/bindiscover"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

// DiscoverYTDLP discovers yt-dlp installations across configured path, shared tools, plugin data, and OS package managers.
func DiscoverYTDLP(ctx context.Context, configuredPath, sharedToolsDir, dataDir string, probeVersion bool) []bindiscover.Candidate {
	return DiscoverYTDLPWith(ctx, nil, configuredPath, sharedToolsDir, dataDir, probeVersion)
}

// DiscoverYTDLPWith runs yt-dlp discovery using the supplied Discoverer (or bindiscover.Default() when nil).
func DiscoverYTDLPWith(ctx context.Context, d bindiscover.Discoverer, configuredPath, sharedToolsDir, dataDir string, probeVersion bool) []bindiscover.Candidate {
	if d == nil {
		d = bindiscover.Default()
	}
	return d.Discover(ctx, bindiscover.Spec{
		Names:          []string{"yt-dlp"},
		ConfiguredPath: strings.TrimSpace(configuredPath),
		SharedToolsDir: strings.TrimSpace(sharedToolsDir),
		PluginDataDir:  strings.TrimSpace(dataDir),
		VersionArgs:    []string{"--version"},
		ProbeVersion:   probeVersion,
	})
}

// DiscoverFFmpeg discovers ffmpeg installations across configured path, shared tools, plugin data, and OS package managers.
func DiscoverFFmpeg(ctx context.Context, configuredPath, sharedToolsDir, dataDir string, probeVersion bool) []bindiscover.Candidate {
	return DiscoverFFmpegWith(ctx, nil, configuredPath, sharedToolsDir, dataDir, probeVersion)
}

// DiscoverFFmpegWith runs ffmpeg discovery using the supplied Discoverer (or bindiscover.Default() when nil).
func DiscoverFFmpegWith(ctx context.Context, d bindiscover.Discoverer, configuredPath, sharedToolsDir, dataDir string, probeVersion bool) []bindiscover.Candidate {
	if d == nil {
		d = bindiscover.Default()
	}
	return d.Discover(ctx, bindiscover.Spec{
		Names:          []string{"ffmpeg"},
		ConfiguredPath: strings.TrimSpace(configuredPath),
		SharedToolsDir: strings.TrimSpace(sharedToolsDir),
		PluginDataDir:  strings.TrimSpace(dataDir),
		VersionArgs:    []string{"-version"},
		ProbeVersion:   probeVersion,
	})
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
			log.Error("rejected symlink in downloaded archive", "entry", pluginapi.RedactString(f.Name))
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
