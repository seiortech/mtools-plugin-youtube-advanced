package engine

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

// DownloadError preserves yt-dlp stderr for structured classification in RunWithRetry.
type DownloadError struct {
	Cause  error
	Stderr string
}

func (e *DownloadError) Error() string {
	if msg := ExtractLastError(e.Stderr); msg != "" {
		return msg
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return "yt-dlp failed"
}

func (e *DownloadError) Unwrap() error { return e.Cause }

// DownloadJob executes a yt-dlp download and streams progress updates.
type DownloadJob struct {
	BinaryPath string
	FFmpegPath string
	CommandOptions
}

// Run executes yt-dlp, parses stdout/stderr progress lines, and removes partial
// files only on explicit context cancellation (preserving .part across retries).
func (j DownloadJob) Run(ctx context.Context, progress func(pluginapi.Progress)) (pluginapi.RunResult, error) {
	if strings.TrimSpace(j.BinaryPath) == "" {
		return pluginapi.RunResult{}, ErrMissingBinary
	}

	opts := j.CommandOptions
	opts.FFmpegPath = j.FFmpegPath
	args, err := BuildArgs(opts)
	if err != nil {
		return pluginapi.RunResult{}, err
	}

	outDir := strings.TrimSpace(j.OutputDir)
	if outDir == "" {
		outDir = "."
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return pluginapi.RunResult{}, fmt.Errorf("create output directory: %w", err)
	}

	cmd := exec.CommandContext(ctx, j.BinaryPath, args...)
	prepareCommand(cmd)
	cmd.Dir = outDir

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return pluginapi.RunResult{}, fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return pluginapi.RunResult{}, fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return pluginapi.RunResult{}, fmt.Errorf("start yt-dlp: %w", err)
	}

	stderrTail := NewTailBuffer(64 * 1024)
	var (
		mu              sync.Mutex
		destinations    []string
		jobDestinations = make(map[string]struct{})
		lastPercent     float64
		lastUpdate      time.Time
		wg              sync.WaitGroup
	)

	log := pluginapi.LoggerFromContext(ctx).With("component", "job")
	started := time.Now()
	if previewCmd, perr := FormatCommandPreview(j.BinaryPath, opts); perr == nil {
		log.Info("download job started", "cmd_preview", previewCmd, "out_dir", filepath.Base(outDir))
	}

	handleLine := func(line string, isErr bool) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return
		}

		var emitProg *pluginapi.Progress
		if isErr {
			_, _ = stderrTail.Write([]byte(trimmed + "\n"))
		}
		mu.Lock()

		if dest, ok := extractDestination(trimmed); ok {
			if _, exists := jobDestinations[dest]; !exists {
				jobDestinations[dest] = struct{}{}
				destinations = append(destinations, dest)
			}
		}

		if pct, detail, ok := ParseProgressLine(trimmed); ok {
			if pct >= lastPercent || pct < 1.0 {
				lastPercent = pct
			}
			now := time.Now()
			if progress != nil && (lastUpdate.IsZero() || now.Sub(lastUpdate) >= 150*time.Millisecond || pct >= 100) {
				lastUpdate = now
				emitProg = &pluginapi.Progress{
					Done:    lastPercent,
					Total:   100,
					Unit:    "%",
					Message: formatProgressMessage(pct, detail),
				}
			}
		} else if stage, ok := extractPostProcessStage(trimmed); ok && progress != nil {
			log.Debug("post-process stage", "stage", stage)
			emitProg = &pluginapi.Progress{
				Done:    lastPercent,
				Total:   100,
				Unit:    "%",
				Message: stage,
			}
		}
		mu.Unlock()

		if emitProg != nil && progress != nil {
			progress(*emitProg)
		}
	}

	wg.Add(2)
	go func() {
		defer wg.Done()
		scanLines(stdout, func(l string) { handleLine(l, false) })
	}()
	go func() {
		defer wg.Done()
		scanLines(stderr, func(l string) { handleLine(l, true) })
	}()

	wg.Wait()
	waitErr := cmd.Wait()

	mu.Lock()
	capturedDest := append([]string(nil), destinations...)
	capturedJobDests := make(map[string]struct{}, len(jobDestinations))
	for k := range jobDestinations {
		capturedJobDests[k] = struct{}{}
	}
	capturedStderr := stderrTail.String()
	mu.Unlock()

	if ctx.Err() != nil {
		cleanJobPartialFiles(outDir, capturedJobDests)
		log.Info("download job canceled", "duration_ms", time.Since(started).Milliseconds())
		return pluginapi.RunResult{}, ctx.Err()
	}

	if waitErr != nil {
		log.Warn("download step failed", "duration_ms", time.Since(started).Milliseconds(), "stderr_tail", ExtractLastError(capturedStderr))
		return pluginapi.RunResult{}, &DownloadError{
			Cause:  waitErr,
			Stderr: capturedStderr,
		}
	}

	if progress != nil {
		progress(pluginapi.Progress{
			Done:    100,
			Total:   100,
			Unit:    "%",
			Message: "Download complete",
		})
	}

	resolved := resolveFinalOutputs(outDir, capturedDest, j.OutputFormat)
	summary := "Downloaded media"
	if len(resolved) == 1 {
		summary = fmt.Sprintf("Saved %s", filepath.Base(resolved[0]))
	} else if len(resolved) > 1 {
		summary = fmt.Sprintf("Saved %d files", len(resolved))
	}
	log.Info("download job complete", "outputs", len(resolved), "duration_ms", time.Since(started).Milliseconds())

	return pluginapi.RunResult{
		Outputs: resolved,
		Summary: summary,
	}, nil
}

func scanLines(r io.Reader, fn func(string)) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		fn(sc.Text())
	}
}

func extractDestination(line string) (string, bool) {
	prefixes := []string{
		"[download] Destination: ",
		"[info] Writing video subtitles to: ",
		"[Merger] Merging formats into \"",
		"[ExtractAudio] Destination: ",
		"[VideoConvertor] Converting video from ",
		"[VideoRemuxer] Remuxing video from ",
		"[MoveFiles] Moving file \"",
	}
	for _, p := range prefixes {
		if idx := strings.Index(line, p); idx >= 0 {
			rest := line[idx+len(p):]
			if p == "[Merger] Merging formats into \"" {
				rest = strings.TrimSuffix(rest, "\"")
				return strings.TrimSpace(rest), rest != ""
			}
			if p == "[VideoConvertor] Converting video from " || p == "[VideoRemuxer] Remuxing video from " {
				if toIdx := strings.Index(rest, " to "); toIdx >= 0 {
					target := strings.TrimSpace(rest[toIdx+4:])
					target = strings.Trim(target, "\"")
					return target, target != ""
				}
				return "", false
			}
			if p == "[MoveFiles] Moving file \"" {
				if toIdx := strings.Index(rest, "\" to \""); toIdx >= 0 {
					target := strings.TrimSpace(rest[toIdx+6:])
					target = strings.TrimSuffix(target, "\"")
					return target, target != ""
				}
				return "", false
			}
			return strings.TrimSpace(rest), rest != ""
		}
	}
	if strings.HasPrefix(line, "[download] ") && strings.HasSuffix(line, " has already been downloaded") {
		rest := strings.TrimPrefix(line, "[download] ")
		rest = strings.TrimSuffix(rest, " has already been downloaded")
		return strings.TrimSpace(rest), rest != ""
	}
	return "", false
}

func extractPostProcessStage(line string) (string, bool) {
	switch {
	case strings.Contains(line, "[Merger]"):
		return "Merging video & audio streams...", true
	case strings.Contains(line, "[ExtractAudio]"):
		return "Extracting & converting audio...", true
	case strings.Contains(line, "[SponsorBlock]"):
		return "Applying SponsorBlock segments...", true
	case strings.Contains(line, "[EmbedSubtitle]"):
		return "Embedding subtitles...", true
	case strings.Contains(line, "[EmbedThumbnail]"):
		return "Embedding thumbnail...", true
	case strings.Contains(line, "[Metadata]"):
		return "Writing metadata & chapters...", true
	case strings.Contains(line, "[VideoConvertor]") || strings.Contains(line, "[VideoRemuxer]"):
		return "Converting container format...", true
	default:
		return "", false
	}
}

func formatProgressMessage(pct float64, detail string) string {
	if detail == "" {
		return fmt.Sprintf("Downloading %.1f%%", pct)
	}
	return fmt.Sprintf("Downloading %.1f%% (%s)", pct, detail)
}

func resolveFinalOutputs(outDir string, destinations []string, outputFormat string) []string {
	var valid []string
	seen := make(map[string]struct{})
	addIfExists := func(p string) {
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(outDir, abs)
		}
		abs = filepath.Clean(abs)
		if _, ok := seen[abs]; ok {
			return
		}
		if info, err := os.Stat(abs); err == nil && !info.IsDir() {
			seen[abs] = struct{}{}
			valid = append(valid, abs)
		}
	}

	for _, d := range destinations {
		addIfExists(d)
	}

	if len(valid) == 0 && len(destinations) > 0 && outputFormat != "" && outputFormat != "auto" {
		for _, d := range destinations {
			ext := filepath.Ext(d)
			base := strings.TrimSuffix(d, ext)
			addIfExists(base + "." + outputFormat)
		}
	}

	return valid
}

func cleanJobPartialFiles(outDir string, jobDestinations map[string]struct{}) {
	if len(jobDestinations) == 0 {
		return
	}
	bases := make([]string, 0, len(jobDestinations))
	for dest := range jobDestinations {
		bases = append(bases, filepath.Base(dest))
	}

	entries, err := os.ReadDir(outDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		isPart := strings.HasSuffix(name, ".part") ||
			strings.HasSuffix(name, ".ytdl") ||
			strings.Contains(name, ".part-Frag")
		if !isPart {
			continue
		}
		for _, base := range bases {
			stem := strings.TrimSuffix(base, filepath.Ext(base))
			if strings.HasPrefix(name, base) || (stem != "" && strings.HasPrefix(name, stem+".")) {
				_ = os.Remove(filepath.Join(outDir, name))
				break
			}
		}
	}
}
