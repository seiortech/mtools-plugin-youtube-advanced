package engine

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestClassifyErrorAndRetry(t *testing.T) {
	if kind, _ := ClassifyError(ErrMissingBinary, ""); kind != ErrKindPermanent {
		t.Fatalf("expected permanent for missing binary, got %v", kind)
	}
	if kind, _ := ClassifyError(context.Canceled, ""); kind != ErrKindCanceled {
		t.Fatalf("expected canceled, got %v", kind)
	}
	if kind, _ := ClassifyError(os.ErrDeadlineExceeded, "ERROR: HTTP Error 429: Too Many Requests"); kind != ErrKindRetryable {
		t.Fatalf("expected retryable for 429, got %v", kind)
	}
	if kind, _ := ClassifyError(os.ErrInvalid, "ERROR: Private video"); kind != ErrKindPermanent {
		t.Fatalf("expected permanent for private video, got %v", kind)
	}
}

func TestDownloadJobRetryAndCancelIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}

	dir := t.TempDir()
	outDir := filepath.Join(dir, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Unrelated partial file must NOT be deleted on cancel.
	otherPart := filepath.Join(outDir, "other_video.mp4.part")
	if err := os.WriteFile(otherPart, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	attemptFile := filepath.Join(dir, "attempts")
	script := filepath.Join(dir, "fake-ytdlp.sh")
	body := `#!/bin/sh
echo "[download] Destination: ` + filepath.Join(outDir, "myclip.mp4") + `"
touch "` + filepath.Join(outDir, "myclip.mp4.part") + `"
COUNT=0
if [ -f "` + attemptFile + `" ]; then COUNT=$(cat "` + attemptFile + `"); fi
COUNT=$((COUNT + 1))
echo "$COUNT" > "` + attemptFile + `"
if [ "$COUNT" -lt 2 ]; then
  echo "ERROR: HTTP Error 503: Service Unavailable" >&2
  exit 1
fi
rm -f "` + filepath.Join(outDir, "myclip.mp4.part") + `"
echo "done" > "` + filepath.Join(outDir, "myclip.mp4") + `"
echo "[download] 100.0% of 1.00MiB at 1.00MiB/s ETA 00:00"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	job := DownloadJob{
		BinaryPath: script,
		CommandOptions: CommandOptions{
			URL:       "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
			OutputDir: outDir,
		},
	}
	res, err := job.RunWithRetry(t.Context(), RetryPolicy{
		MaxAttempts: 3,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    20 * time.Millisecond,
	}, func(pluginapi.Progress) {})
	if err != nil {
		t.Fatalf("RunWithRetry failed: %v", err)
	}
	if len(res.Outputs) != 1 || filepath.Base(res.Outputs[0]) != "myclip.mp4" {
		t.Fatalf("unexpected outputs: %v", res.Outputs)
	}

	// Now test explicit cancel removes only this job's .part file.
	slowScript := filepath.Join(dir, "slow-ytdlp.sh")
	slowBody := `#!/bin/sh
echo "[download] Destination: ` + filepath.Join(outDir, "canceled_job.mp4") + `"
touch "` + filepath.Join(outDir, "canceled_job.mp4.part") + `"
sleep 5
`
	if err := os.WriteFile(slowScript, []byte(slowBody), 0o755); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
	defer cancel()
	_, _ = (DownloadJob{
		BinaryPath: slowScript,
		CommandOptions: CommandOptions{
			URL:       "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
			OutputDir: outDir,
		},
	}).Run(cctx, nil)

	if _, err := os.Stat(filepath.Join(outDir, "canceled_job.mp4.part")); !os.IsNotExist(err) {
		t.Fatal("expected canceled job's .part file to be removed")
	}
	if _, err := os.Stat(otherPart); err != nil {
		t.Fatalf("expected unrelated .part file to remain: %v", err)
	}
}

func TestExtractSubtitleDestination(t *testing.T) {
	dest, ok := extractDestination("[info] Writing video subtitles to: /tmp/My Video.en.vtt")
	if !ok || dest != "/tmp/My Video.en.vtt" {
		t.Fatalf("expected subtitle destination, got %q, %v", dest, ok)
	}
}
