package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/liveui"
	"github.com/seiortech/mtools-sdk/job"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

type ytRunner struct {
	dataDir string
	app     *liveui.App
}

func resolvePluginDataDir(fallback string, settings map[string]string) string {
	if settings != nil {
		if dd := strings.TrimSpace(settings[pluginapi.SettingPluginDataDir]); dd != "" {
			return filepath.Clean(dd)
		}
	}
	return fallback
}

func (r *ytRunner) resolveYTDLP(ctx context.Context, settings map[string]string) (string, error) {
	if resolved, ok := pluginapi.NewSharedTools(settings).Resolve(settings["binary_path"], pluginapi.SharedToolSpec{
		FileName:      "yt-dlp",
		IsExecutable:  true,
		CheckPATH:     true,
		CheckSiblings: true,
	}); ok {
		return resolved, nil
	}
	dataDir := resolvePluginDataDir(r.dataDir, settings)
	if p, err := engine.ResolveBinary(settings["binary_path"], dataDir); err == nil {
		return p, nil
	}
	sharedDir := ""
	if settings != nil {
		sharedDir = settings[pluginapi.SettingSharedToolsDir]
	}
	if cands := engine.DiscoverYTDLP(ctx, settings["binary_path"], sharedDir, dataDir, false); len(cands) > 0 {
		return cands[0].Path, nil
	}
	return "", engine.ErrMissingBinary
}

func (r *ytRunner) resolveFFmpeg(ctx context.Context, settings map[string]string) (string, error) {
	if resolved, ok := pluginapi.NewSharedTools(settings).Resolve(settings["ffmpeg_path"], pluginapi.SharedToolSpec{
		FileName:      "ffmpeg",
		IsExecutable:  true,
		CheckPATH:     true,
		CheckSiblings: true,
	}); ok {
		return resolved, nil
	}
	dataDir := resolvePluginDataDir(r.dataDir, settings)
	if p, err := engine.ResolveFFmpeg(settings["ffmpeg_path"], dataDir); err == nil {
		return p, nil
	}
	sharedDir := ""
	if settings != nil {
		sharedDir = settings[pluginapi.SettingSharedToolsDir]
	}
	if cands := engine.DiscoverFFmpeg(ctx, settings["ffmpeg_path"], sharedDir, dataDir, false); len(cands) > 0 {
		return cands[0].Path, nil
	}
	return "", engine.ErrMissingFFmpeg
}

func (r *ytRunner) Inspect(ctx context.Context, params pluginapi.InspectParams) (pluginapi.InspectResult, error) {
	log := pluginapi.LoggerFromContext(ctx).With("component", "runner")
	ytPath, ytErr := r.resolveYTDLP(ctx, params.Settings)
	ffPath, ffErr := r.resolveFFmpeg(ctx, params.Settings)

	ytStatus := pluginapi.HelperStatus{Found: ytErr == nil, Path: ytPath}
	if ytErr != nil {
		ytStatus.Message = "yt-dlp not found — click Download yt-dlp."
		log.Warn("yt-dlp helper missing")
	} else {
		ytStatus.Message = "yt-dlp ready (" + filepath.Base(ytPath) + ")"
		log.Debug("yt-dlp helper ready", "bin", filepath.Base(ytPath))
	}

	ffStatus := pluginapi.HelperStatus{Found: ffErr == nil, Path: ffPath}
	if ffErr != nil {
		ffStatus.Message = "ffmpeg not found — needed for merging, clipping, GIFs, and HD frames."
		log.Warn("ffmpeg helper missing")
	} else {
		ffStatus.Message = "ffmpeg ready (" + filepath.Base(ffPath) + ")"
		log.Debug("ffmpeg helper ready", "bin", filepath.Base(ffPath))
	}

	return pluginapi.InspectResult{
		HelperStatus: map[string]pluginapi.HelperStatus{
			"yt-dlp": ytStatus,
			"ffmpeg": ffStatus,
		},
	}, nil
}

func (r *ytRunner) Run(ctx context.Context, params pluginapi.RunParams, emit func(pluginapi.Progress) error) (pluginapi.RunResult, error) {
	log := pluginapi.LoggerFromContext(ctx).With("component", "runner", "action", params.Action, "job_id", params.JobID)
	switch params.Action {
	case "fetch_ytdlp":
		log.Info("fetching yt-dlp")
		_ = emit(pluginapi.Progress{JobID: params.JobID, Done: 5, Total: 100, Unit: "%", Message: "Downloading yt-dlp..."})
		targetDir := liveui.ExpandHome(firstInput(params.Inputs, "output_dir"))
		if targetDir == "" {
			targetDir = params.SharedToolsDir()
		}
		if targetDir == "" {
			targetDir = filepath.Join(resolvePluginDataDir(r.dataDir, params.Settings), "bin")
		}
		dest, err := engine.EnsureYTDLPInDir(ctx, targetDir, func(done, total int64) {
			pct := 50.0
			if total > 0 {
				pct = float64(done) / float64(total) * 100
			}
			_ = emit(pluginapi.Progress{JobID: params.JobID, Done: pct, Total: 100, Unit: "%", Message: fmt.Sprintf("Downloading yt-dlp %.0f%%", pct)})
		})
		if err != nil {
			log.Error("fetch_ytdlp failed", "err", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		if r.app != nil {
			r.app.InvalidateBinaryCaches()
		}
		log.Info("fetch_ytdlp complete", "file", filepath.Base(dest))
		return pluginapi.RunResult{JobID: params.JobID, Outputs: []string{dest}, Summary: "Installed yt-dlp at " + dest}, nil

	case "fetch_ffmpeg":
		log.Info("fetching ffmpeg")
		_ = emit(pluginapi.Progress{JobID: params.JobID, Done: 5, Total: 100, Unit: "%", Message: "Downloading ffmpeg..."})
		targetDir := liveui.ExpandHome(firstInput(params.Inputs, "output_dir"))
		if targetDir == "" {
			targetDir = params.SharedToolsDir()
		}
		if targetDir == "" {
			targetDir = filepath.Join(resolvePluginDataDir(r.dataDir, params.Settings), "bin")
		}
		dest, err := engine.EnsureFFmpegInDir(ctx, targetDir, func(done, total int64) {
			pct := 50.0
			if total > 0 {
				pct = float64(done) / float64(total) * 100
			}
			_ = emit(pluginapi.Progress{JobID: params.JobID, Done: pct, Total: 100, Unit: "%", Message: fmt.Sprintf("Downloading ffmpeg %.0f%%", pct)})
		})
		if err != nil {
			log.Error("fetch_ffmpeg failed", "err", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		if r.app != nil {
			r.app.InvalidateBinaryCaches()
		}
		log.Info("fetch_ffmpeg complete", "file", filepath.Base(dest))
		return pluginapi.RunResult{JobID: params.JobID, Outputs: []string{dest}, Summary: "Installed ffmpeg at " + dest}, nil

	case "update_ytdlp":
		log.Info("updating yt-dlp")
		ytPath, err := r.resolveYTDLP(ctx, params.Settings)
		if err != nil {
			log.Warn("update_ytdlp failed: yt-dlp missing", "err", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		msg, err := engine.UpdateYTDLP(ctx, ytPath)
		if err != nil {
			log.Error("update_ytdlp failed", "err", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		log.Info("update_ytdlp complete")
		return pluginapi.RunResult{JobID: params.JobID, Summary: msg}, nil

	case "download":
		ytPath, err := r.resolveYTDLP(ctx, params.Settings)
		if err != nil {
			log.Warn("download failed: yt-dlp missing", "err", pluginapi.RedactString(err.Error()))
			return pluginapi.RunResult{JobID: params.JobID}, err
		}
		ffPath, _ := r.resolveFFmpeg(ctx, params.Settings)
		outDir := liveui.ExpandHome(firstInput(params.Inputs, "output_dir"))
		if outDir == "" {
			outDir = liveui.ExpandHome(params.Settings["download_dir"])
		}
		if outDir == "" {
			outDir = liveui.ExpandHome("~/Downloads")
		}
		opts := engine.CommandOptions{
			URL:            firstInput(params.Inputs, "url"),
			OutputDir:      outDir,
			EmbedSubtitles: params.Settings["embed_subtitles"] == "true",
		}
		switch params.Settings["quality"] {
		case "best":
			opts.VideoStream = "bestvideo"
		case "2160":
			opts.VideoStream = "bestvideo[height<=2160]"
		case "1440":
			opts.VideoStream = "bestvideo[height<=1440]"
		case "720":
			opts.VideoStream = "bestvideo[height<=720]"
		case "audio":
			opts.VideoStream = "none"
			opts.OutputFormat = "mp3"
		default:
			opts.VideoStream = "bestvideo[height<=1080]"
		}
		log.Info("starting download action", "url", pluginapi.RedactURL(opts.URL), "out_dir", filepath.Base(outDir))
		dlJob := engine.DownloadJob{
			BinaryPath:     ytPath,
			FFmpegPath:     ffPath,
			CommandOptions: opts,
		}
		res, err := dlJob.RunWithRetry(ctx, engine.DefaultRetryPolicy(), func(p pluginapi.Progress) {
			p.JobID = params.JobID
			_ = emit(p)
		})
		if err != nil {
			log.Error("download action failed", "err", pluginapi.RedactString(err.Error()))
			return res, err
		}
		log.Info("download action complete", "outputs", len(res.Outputs))
		if histDir := resolvePluginDataDir(r.dataDir, params.Settings); histDir != "" {
			outFile := ""
			if len(res.Outputs) > 0 {
				outFile = res.Outputs[0]
			}
			title := filepath.Base(outFile)
			if title == "" || title == "." {
				title = "YouTube Download"
			}
			outDir := outDir
			if outFile != "" {
				outDir = filepath.Dir(outFile)
			}
			store := job.NewHistoryStore[job.HistoryEntry](filepath.Join(histDir, "history.json"))
			if hErr := store.Add(job.HistoryEntry{
				ID:          fmt.Sprintf("ytadv-rpc-%d", time.Now().UnixNano()),
				Operation:   "download",
				Title:       title,
				Summary:     pluginapi.RedactString(res.Summary),
				OutputFile:  outFile,
				OutputDir:   outDir,
				Outputs:     append([]string(nil), res.Outputs...),
				FileCount:   len(res.Outputs),
				Status:      "done",
				CompletedAt: time.Now().UTC(),
			}); hErr != nil {
				log.Warn("failed to record rpc history", "err", pluginapi.RedactString(hErr.Error()))
			}
		}
		return res, nil

	default:
		log.Warn("unknown rpc action")
		return pluginapi.RunResult{JobID: params.JobID}, fmt.Errorf("unknown action: %s", params.Action)
	}
}

func firstInput(inputs map[string][]string, key string) string {
	vals := inputs[key]
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// pluginVersion is the plugin version matching manifest.json; release builds
// may inject it via -ldflags "-X main.pluginVersion=<X.Y.Z>".
var pluginVersion = "0.0.1"

func main() {
	dataDir := os.Getenv("MTOOLS_PLUGIN_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(os.TempDir(), "mtools-youtube-advanced")
	}

	app := liveui.NewApp(dataDir)
	defer func() { _ = app.Close(context.Background()) }()

	runner := &ytRunner{dataDir: dataDir, app: app}
	identity := pluginapi.InitializeResult{
		Protocol: pluginapi.Protocol,
		PluginID: "com.mtools.youtube-advanced",
		Version:  pluginVersion,
	}

	if err := pluginapi.ServeLive(context.Background(), os.Stdin, os.Stdout, identity, runner, app); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
