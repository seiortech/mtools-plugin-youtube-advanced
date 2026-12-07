package preview

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/engine"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	maxHLSPlaylistBytes  = 4 * 1024 * 1024
	maxHLSSegments       = 16384
	maxEmbedStateBytes   = 4096
)

// EmbedCommand is a playback command sent from the native plugin UI to the
// loopback YouTube IFrame bridge over SSE.
type EmbedCommand struct {
	Action string  `json:"action"` // "play", "pause", "stop", "seek", "mute", "unmute", "volume"
	Value  float64 `json:"value,omitempty"`
}

// EmbedPlayerState is telemetry reported by the loopback YouTube IFrame bridge
// back to the plugin over POST /e/<token>/<rev>/state.
type EmbedPlayerState struct {
	Rev       uint64  `json:"-"`
	Ready     bool    `json:"ready"`
	Pos       float64 `json:"pos"`
	Duration  float64 `json:"duration"`
	Playing   bool    `json:"playing"`
	Ended     bool    `json:"ended"`
	Muted     bool    `json:"muted"`
	Volume    float64 `json:"volume"`
	ErrorCode int     `json:"errorCode"`
}

var validYTVideoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// StreamAudioSpec configures a companion audio-only HLS playlist paired with
// a video-only HLS playlist in StreamProxy.
type StreamAudioSpec struct {
	URL       string
	Headers   map[string]string
	Width     int
	Height    int
	Bandwidth int
}

type hlsSegment struct {
	url     string
	headers map[string]string
	isAudio bool
}

type streamSource struct {
	rev          uint64
	rawURL       string
	headers      map[string]string
	audioURL     string
	audioHeaders map[string]string
	width        int
	height       int
	bandwidth    int
	proxyURL     string
	ext          string
	client       *http.Client

	segMu    sync.Mutex
	segSeq   uint64
	segByID  map[string]hlsSegment
	segByURL map[string]string
}

// StreamProxy serves a single active remote media URL over a local loopback HTTP
// range proxy (supporting progressive MP4 and rewritten HLS .m3u8 playlists)
// and an optional loopback YouTube embed wrapper for untrusted WebView fallback.
type StreamProxy struct {
	mu            sync.RWMutex
	logger        *slog.Logger
	ln            net.Listener
	srv           *http.Server
	addr          string
	token         string
	rev           uint64
	active        *streamSource
	embedRev      uint64
	activeEmbedID string
	onEmbedState  func(EmbedPlayerState)
	embedSubMu    sync.Mutex
	embedSubs     map[chan EmbedCommand]uint64
	closed        bool
}

func NewStreamProxy(logger *slog.Logger) *StreamProxy {
	if logger == nil {
		logger = pluginapi.DefaultLogger()
	}
	return &StreamProxy{
		logger: logger.With("component", "stream_proxy"),
	}
}

func (p *StreamProxy) SetLogger(logger *slog.Logger) {
	if logger == nil {
		return
	}
	p.mu.Lock()
	p.logger = logger.With("component", "stream_proxy")
	p.mu.Unlock()
}

func (p *StreamProxy) ensureStartedLocked() error {
	if p.closed {
		return errors.New("stream proxy closed")
	}
	if p.srv != nil {
		return nil
	}
	var tok [16]byte
	if _, err := rand.Read(tok[:]); err != nil {
		return fmt.Errorf("stream proxy token: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("stream proxy listen: %w", err)
	}
	p.token = hex.EncodeToString(tok[:])
	p.ln = ln
	p.addr = ln.Addr().String()
	p.srv = &http.Server{
		Handler:           http.HandlerFunc(p.serveHTTP),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	srv := p.srv
	log := p.logger
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("stream proxy server stopped unexpectedly", "err", pluginapi.RedactString(err.Error()))
		}
	}()
	log.Info("stream proxy listening", "addr", p.addr)
	return nil
}

// SetSource registers an upstream http/https media URL and returns a local
// loopback URL ending with a container extension (default ".mp4").
func (p *StreamProxy) SetSource(rawURL string, headers map[string]string, proxyURL, ext string) (string, error) {
	return p.SetSourceWithAudio(rawURL, headers, proxyURL, ext, nil)
}

// SetSourceWithAudio registers an upstream http/https media URL and an optional
// companion audio HLS playlist (for split video+audio .m3u8 streams).
func (p *StreamProxy) SetSourceWithAudio(rawURL string, headers map[string]string, proxyURL, ext string, audio *StreamAudioSpec) (string, error) {
	cleanURL, err := engine.ParseURL(rawURL)
	if err != nil {
		return "", err
	}
	cleanExt := sanitizeVideoExt(ext)
	var cleanAudioURL string
	var audioHeaders map[string]string
	var width, height, bandwidth int
	if cleanExt == ".m3u8" && audio != nil && strings.TrimSpace(audio.URL) != "" {
		cleanAudioURL, err = engine.ParseURL(audio.URL)
		if err != nil {
			return "", err
		}
		audioHeaders = cloneSafeHeaders(audio.Headers)
		if len(audioHeaders) == 0 {
			audioHeaders = cloneSafeHeaders(headers)
		}
		width = audio.Width
		height = audio.Height
		bandwidth = audio.Bandwidth
	}
	client, err := buildStreamClient(proxyURL)
	if err != nil {
		return "", err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureStartedLocked(); err != nil {
		return "", err
	}
	p.rev++
	p.active = &streamSource{
		rev:          p.rev,
		rawURL:       cleanURL,
		headers:      cloneSafeHeaders(headers),
		audioURL:     cleanAudioURL,
		audioHeaders: audioHeaders,
		width:        width,
		height:       height,
		bandwidth:    bandwidth,
		proxyURL:     strings.TrimSpace(proxyURL),
		ext:          cleanExt,
		client:       client,
		segByID:      make(map[string]hlsSegment),
		segByURL:     make(map[string]string),
	}
	localURL := fmt.Sprintf("http://%s/s/%s/%d/stream%s", p.addr, p.token, p.rev, cleanExt)
	p.logger.Debug("stream source updated", "rev", p.rev, "ext", cleanExt, "paired_audio", cleanAudioURL != "", "url", pluginapi.RedactURL(cleanURL))
	return localURL, nil
}

// SetEmbedVideoID registers an 11-character YouTube video ID and returns a
// strict loopback URL serving a minimal iframe embed page.
func (p *StreamProxy) SetEmbedVideoID(videoID string) (string, error) {
	vid := strings.TrimSpace(videoID)
	if !validYTVideoIDPattern.MatchString(vid) {
		return "", errors.New("invalid YouTube video ID")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ensureStartedLocked(); err != nil {
		return "", err
	}
	p.embedRev++
	p.activeEmbedID = vid
	rev := p.embedRev
	localURL := fmt.Sprintf("http://%s/e/%s/%d/embed.html", p.addr, p.token, rev)
	p.closeEmbedSubsLocked()
	p.logger.Debug("embed preview updated", "embed_rev", rev)
	return localURL, nil
}

// EmbedRev returns the current monotonic YouTube embed revision.
func (p *StreamProxy) EmbedRev() uint64 {
	p.mu.RLock()
	rev := p.embedRev
	p.mu.RUnlock()
	return rev
}

// SetEmbedStateHandler registers a callback invoked when the loopback YouTube
// IFrame bridge posts a player state update.
func (p *StreamProxy) SetEmbedStateHandler(fn func(EmbedPlayerState)) {
	p.mu.Lock()
	p.onEmbedState = fn
	p.mu.Unlock()
}

// SendEmbedCommand enqueues a command for any active SSE subscriber on the
// current embed revision without blocking.
func (p *StreamProxy) SendEmbedCommand(cmd EmbedCommand) bool {
	switch cmd.Action {
	case "play", "pause", "stop", "seek", "mute", "unmute", "volume":
	default:
		return false
	}
	if math.IsNaN(cmd.Value) || math.IsInf(cmd.Value, 0) {
		return false
	}

	p.mu.RLock()
	closed := p.closed
	rev := p.embedRev
	vid := p.activeEmbedID
	p.mu.RUnlock()
	if closed || rev == 0 || vid == "" {
		return false
	}

	p.embedSubMu.Lock()
	defer p.embedSubMu.Unlock()
	sent := false
	for ch, subRev := range p.embedSubs {
		if subRev != rev {
			continue
		}
		select {
		case ch <- cmd:
			sent = true
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- cmd:
				sent = true
			default:
			}
		}
	}
	return sent
}

func (p *StreamProxy) closeEmbedSubsLocked() {
	p.embedSubMu.Lock()
	for ch := range p.embedSubs {
		close(ch)
		delete(p.embedSubs, ch)
	}
	p.embedSubMu.Unlock()
}

// Clear drops any active upstream source and embed target so subsequent requests return 404.
func (p *StreamProxy) Clear() {
	p.mu.Lock()
	p.active = nil
	p.activeEmbedID = ""
	p.mu.Unlock()
	p.closeEmbedSubsLocked()
}

// Close shuts down the loopback HTTP server cleanly.
func (p *StreamProxy) Close(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.active = nil
	p.activeEmbedID = ""
	srv := p.srv
	p.srv = nil
	p.ln = nil
	log := p.logger
	p.mu.Unlock()
	p.closeEmbedSubsLocked()

	if srv == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	err := srv.Shutdown(shutCtx)
	if err != nil {
		_ = srv.Close()
	}
	log.Debug("stream proxy closed")
	return err
}

func (p *StreamProxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/e/") {
		p.serveEmbedHTTP(w, r)
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Expected paths:
	//   /s/<token>/<rev>/stream<ext>
	//   /s/<token>/<rev>/seg/<id><ext>
	trimmed := strings.TrimPrefix(r.URL.Path, "/s/")
	if trimmed == r.URL.Path {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) != 3 && !(len(parts) == 4 && parts[2] == "seg") {
		http.NotFound(w, r)
		return
	}
	reqTok, revStr := parts[0], parts[1]
	reqRev, err := strconv.ParseUint(revStr, 10, 64)
	if err != nil || reqRev == 0 {
		http.NotFound(w, r)
		return
	}

	p.mu.RLock()
	tok := p.token
	src := p.active
	log := p.logger
	p.mu.RUnlock()

	if src == nil || len(reqTok) != len(tok) || subtle.ConstantTimeCompare([]byte(reqTok), []byte(tok)) != 1 {
		http.NotFound(w, r)
		return
	}
	if reqRev != src.rev {
		http.NotFound(w, r)
		return
	}

	upstreamURL := src.rawURL
	reqHeaders := src.headers
	isSegment := false
	isAudioTrack := false
	forcePlaylist := false
	if len(parts) == 3 {
		filePart := parts[2]
		if src.ext == ".m3u8" && src.audioURL != "" {
			switch filePart {
			case "stream.m3u8":
				servePairedHLSMaster(w, r, tok, src)
				return
			case "video.m3u8":
				forcePlaylist = true
			case "audio.m3u8":
				upstreamURL = src.audioURL
				reqHeaders = src.audioHeaders
				isAudioTrack = true
				forcePlaylist = true
			default:
				http.NotFound(w, r)
				return
			}
		} else if filePart != "stream"+src.ext {
			http.NotFound(w, r)
			return
		}
	} else {
		isSegment = true
		segFile := parts[3]
		segID := strings.TrimSuffix(segFile, path.Ext(segFile))
		src.segMu.Lock()
		seg, ok := src.segByID[segID]
		src.segMu.Unlock()
		if !ok || seg.url == "" {
			http.NotFound(w, r)
			return
		}
		upstreamURL = seg.url
		reqHeaders = seg.headers
		isAudioTrack = seg.isAudio
	}

	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, upstreamURL, nil)
	if err != nil {
		http.Error(w, "invalid upstream", http.StatusBadGateway)
		return
	}
	for k, v := range reqHeaders {
		upReq.Header.Set(k, v)
	}
	if forcePlaylist || (!isSegment && src.ext == ".m3u8") {
		// Playlists are rewritten in full.
	} else {
		if rng := r.Header.Get("Range"); rng != "" {
			upReq.Header.Set("Range", rng)
		}
		if ifRng := r.Header.Get("If-Range"); ifRng != "" {
			upReq.Header.Set("If-Range", ifRng)
		}
	}

	resp, err := src.client.Do(upReq)
	if err != nil {
		if r.Context().Err() == nil {
			log.Warn("upstream stream request failed", "rev", src.rev, "err", pluginapi.RedactString(err.Error()))
		}
		http.Error(w, "upstream stream error", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	ct := resp.Header.Get("Content-Type")
	isPlaylist := forcePlaylist || (!isSegment && src.ext == ".m3u8") ||
		strings.Contains(strings.ToLower(ct), "mpegurl") ||
		strings.HasSuffix(strings.ToLower(path.Ext(resp.Request.URL.Path)), ".m3u8")

	if isPlaylist && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		bodyBytes, rerr := io.ReadAll(io.LimitReader(resp.Body, maxHLSPlaylistBytes+1))
		if rerr != nil || len(bodyBytes) > maxHLSPlaylistBytes {
			http.Error(w, "upstream playlist error", http.StatusBadGateway)
			return
		}
		rewritten := rewriteHLSPlaylist(string(bodyBytes), resp.Request.URL, tok, src, reqHeaders, isAudioTrack)
		w.Header().Set("Content-Length", strconv.Itoa(len(rewritten)))
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, rewritten)
		return
	}

	if ct == "" || strings.EqualFold(ct, "application/octet-stream") {
		ct = defaultContentTypeForExt(src.ext)
		if isSegment {
			segExt := strings.ToLower(path.Ext(parts[3]))
			if isAudioTrack && (segExt == ".m4s" || segExt == ".mp4") {
				ct = "audio/mp4"
			} else {
				ct = defaultContentTypeForExt(segExt)
			}
		}
	}
	w.Header().Set("Content-Type", ct)
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		w.Header().Set("Content-Range", cr)
	}
	if ar := resp.Header.Get("Accept-Ranges"); ar != "" {
		w.Header().Set("Accept-Ranges", ar)
	} else {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	if etag := resp.Header.Get("ETag"); etag != "" {
		w.Header().Set("ETag", etag)
	}
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		w.Header().Set("Last-Modified", lm)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)

	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, resp.Body)
}

func (p *StreamProxy) serveEmbedHTTP(w http.ResponseWriter, r *http.Request) {
	// Expected paths: /e/<token>/<rev>/{embed.html,bridge.js,cmd,state}
	trimmed := strings.TrimPrefix(r.URL.Path, "/e/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 3 {
		http.NotFound(w, r)
		return
	}
	reqTok, revStr, filePart := parts[0], parts[1], parts[2]
	reqRev, err := strconv.ParseUint(revStr, 10, 64)
	if err != nil || reqRev == 0 {
		http.NotFound(w, r)
		return
	}

	p.mu.RLock()
	tok := p.token
	addr := p.addr
	embedRev := p.embedRev
	vid := p.activeEmbedID
	onState := p.onEmbedState
	closed := p.closed
	p.mu.RUnlock()

	if closed || vid == "" || len(reqTok) != len(tok) || subtle.ConstantTimeCompare([]byte(reqTok), []byte(tok)) != 1 || reqRev != embedRev {
		http.NotFound(w, r)
		return
	}

	switch filePart {
	case "embed.html":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		originParam := ""
		if addr != "" {
			originParam = "&amp;origin=" + html.EscapeString("http://"+addr)
		}
		doc := fmt.Sprintf(`<!doctype html>
<html><head><meta charset="utf-8"><style>
html,body{margin:0;padding:0;width:100%%;height:100%%;overflow:hidden;background:#1F2822;}
iframe{border:0;width:100%%;height:100%%;display:block;}
</style></head><body>
<iframe id="yt" src="https://www.youtube-nocookie.com/embed/%s?enablejsapi=1%s&amp;rel=0&amp;modestbranding=1&amp;playsinline=1" referrerpolicy="strict-origin-when-cross-origin" allow="autoplay; encrypted-media; picture-in-picture; fullscreen" allowfullscreen></iframe>
<script src="/e/%s/%d/bridge.js"></script>
</body></html>`, html.EscapeString(vid), originParam, html.EscapeString(reqTok), reqRev)

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-src https://www.youtube-nocookie.com https://www.youtube.com;")
		w.Header().Set("Content-Length", strconv.Itoa(len(doc)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = io.WriteString(w, doc)

	case "bridge.js":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(embedBridgeJS)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = io.WriteString(w, embedBridgeJS)

	case "cmd":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p.serveEmbedCmdSSE(w, r, reqRev)

	case "state":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, rerr := io.ReadAll(io.LimitReader(r.Body, maxEmbedStateBytes+1))
		if rerr != nil || len(body) > maxEmbedStateBytes {
			http.Error(w, "invalid state payload", http.StatusBadRequest)
			return
		}
		var st EmbedPlayerState
		if err := json.Unmarshal(body, &st); err != nil {
			http.Error(w, "invalid state json", http.StatusBadRequest)
			return
		}
		if math.IsNaN(st.Pos) || math.IsInf(st.Pos, 0) ||
			math.IsNaN(st.Duration) || math.IsInf(st.Duration, 0) ||
			math.IsNaN(st.Volume) || math.IsInf(st.Volume, 0) {
			http.Error(w, "invalid state numbers", http.StatusBadRequest)
			return
		}
		if st.Pos < 0 {
			st.Pos = 0
		}
		if st.Duration < 0 {
			st.Duration = 0
		}
		if st.Volume < 0 {
			st.Volume = 0
		} else if st.Volume > 1 {
			st.Volume = 1
		}
		st.Rev = reqRev
		if onState != nil {
			onState(st)
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		http.NotFound(w, r)
	}
}

func (p *StreamProxy) serveEmbedCmdSSE(w http.ResponseWriter, r *http.Request, reqRev uint64) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	ch := make(chan EmbedCommand, 32)
	p.embedSubMu.Lock()
	p.mu.RLock()
	stillValid := !p.closed && p.embedRev == reqRev && p.activeEmbedID != ""
	p.mu.RUnlock()
	if !stillValid {
		p.embedSubMu.Unlock()
		http.NotFound(w, r)
		return
	}
	if p.embedSubs == nil {
		p.embedSubs = make(map[chan EmbedCommand]uint64)
	}
	p.embedSubs[ch] = reqRev
	p.embedSubMu.Unlock()

	defer func() {
		p.embedSubMu.Lock()
		if _, exists := p.embedSubs[ch]; exists {
			delete(p.embedSubs, ch)
			close(ch)
		}
		p.embedSubMu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": ok\n\n")
	flusher.Flush()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case cmd, ok := <-ch:
			if !ok {
				return
			}
			data, err := json.Marshal(cmd)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

const embedBridgeJS = `(function() {
  var frame = document.getElementById("yt");
  if (!frame) return;
  var parts = window.location.pathname.split("/");
  if (parts.length < 5) return;
  var base = parts.slice(0, 4).join("/");
  var targetOrigin = "https://www.youtube-nocookie.com";
  var state = {
    ready: false,
    pos: 0,
    duration: 0,
    playing: false,
    ended: false,
    muted: false,
    volume: 1,
    errorCode: 0
  };
  var pending = {};
  var lastPost = 0;
  var handshakeTimer = null;
  var handshakeAttempts = 0;

  function postYT(payload) {
    if (!frame.contentWindow) return;
    try {
      frame.contentWindow.postMessage(JSON.stringify(payload), targetOrigin);
    } catch (_) {}
  }

  function postCmd(funcName, args) {
    postYT({ event: "command", func: funcName, args: args || [] });
  }

  function sendHandshake() {
    if (state.ready || handshakeAttempts >= 25) {
      if (handshakeTimer) { clearInterval(handshakeTimer); handshakeTimer = null; }
      return;
    }
    handshakeAttempts++;
    postYT({ event: "listening", id: 1, channel: "widget" });
    postCmd("addEventListener", ["onReady"]);
    postCmd("addEventListener", ["onStateChange"]);
    postCmd("addEventListener", ["onError"]);
  }

  function reportState(force) {
    var now = Date.now();
    if (!force && now - lastPost < 300) return;
    lastPost = now;
    try {
      fetch(base + "/state", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(state),
        keepalive: true
      }).catch(function() {});
    } catch (_) {}
  }

  function execCommand(cmd) {
    if (!cmd || !cmd.action) return;
    switch (cmd.action) {
      case "play":
        postCmd("playVideo", []);
        break;
      case "pause":
        postCmd("pauseVideo", []);
        break;
      case "stop":
        postCmd("seekTo", [Number(cmd.value) || 0, true]);
        postCmd("pauseVideo", []);
        break;
      case "seek":
        postCmd("seekTo", [Number(cmd.value) || 0, true]);
        break;
      case "mute":
        postCmd("mute", []);
        break;
      case "unmute":
        postCmd("unMute", []);
        break;
      case "volume":
        var pct = Math.round(Math.max(0, Math.min(1, Number(cmd.value) || 0)) * 100);
        postCmd("setVolume", [pct]);
        break;
    }
  }

  function flushPending() {
    if (pending.volume) { execCommand(pending.volume); delete pending.volume; }
    if (pending.mute) { execCommand(pending.mute); delete pending.mute; }
    if (pending.seek) { execCommand(pending.seek); delete pending.seek; }
    if (pending.playState) { execCommand(pending.playState); delete pending.playState; }
  }

  function queueOrExec(cmd) {
    if (!state.ready) {
      if (cmd.action === "volume") pending.volume = cmd;
      else if (cmd.action === "mute" || cmd.action === "unmute") pending.mute = cmd;
      else if (cmd.action === "seek") pending.seek = cmd;
      else if (cmd.action === "play" || cmd.action === "pause" || cmd.action === "stop") pending.playState = cmd;
      return;
    }
    execCommand(cmd);
  }

  function applyYTStateCode(code) {
    if (typeof code !== "number") return false;
    var playing = (code === 1);
    var ended = (code === 0);
    var changed = (playing !== state.playing || ended !== state.ended);
    state.playing = playing;
    state.ended = ended;
    return changed;
  }

  window.addEventListener("message", function(ev) {
    if (ev.origin !== "https://www.youtube-nocookie.com" && ev.origin !== "https://www.youtube.com") return;
    if (typeof ev.data !== "string") return;
    var msg;
    try { msg = JSON.parse(ev.data); } catch (_) { return; }
    if (!msg || typeof msg !== "object") return;

    var force = false;
    if (msg.event === "onReady") {
      if (!state.ready) {
        state.ready = true;
        force = true;
        if (handshakeTimer) { clearInterval(handshakeTimer); handshakeTimer = null; }
        flushPending();
      }
    } else if (msg.event === "onStateChange") {
      if (applyYTStateCode(msg.info)) force = true;
    } else if (msg.event === "onError") {
      var ec = Number(msg.info) || 0;
      if (ec !== 0 && ec !== state.errorCode) {
        state.errorCode = ec;
        state.playing = false;
        force = true;
      }
    } else if (msg.event === "infoDelivery" && msg.info && typeof msg.info === "object") {
      if (!state.ready) {
        state.ready = true;
        force = true;
        if (handshakeTimer) { clearInterval(handshakeTimer); handshakeTimer = null; }
        flushPending();
      }
      var info = msg.info;
      if (typeof info.currentTime === "number" && isFinite(info.currentTime)) {
        state.pos = Math.max(0, info.currentTime);
      }
      if (typeof info.duration === "number" && isFinite(info.duration)) {
        state.duration = Math.max(0, info.duration);
      }
      if (typeof info.playerState === "number") {
        if (applyYTStateCode(info.playerState)) force = true;
      }
      if (typeof info.muted === "boolean" && info.muted !== state.muted) {
        state.muted = info.muted;
        force = true;
      }
      if (typeof info.volume === "number" && isFinite(info.volume)) {
        var norm = Math.max(0, Math.min(1, info.volume / 100));
        if (Math.abs(norm - state.volume) > 0.01) {
          state.volume = norm;
          force = true;
        }
      }
      if (typeof info.errorCode === "number" && info.errorCode !== 0 && info.errorCode !== state.errorCode) {
        state.errorCode = info.errorCode;
        state.playing = false;
        force = true;
      }
    }
    if (force || state.playing) {
      reportState(force);
    }
  });

  var es = new EventSource(base + "/cmd");
  es.onmessage = function(ev) {
    if (!ev || !ev.data) return;
    try {
      var cmd = JSON.parse(ev.data);
      queueOrExec(cmd);
    } catch (_) {}
  };

  frame.addEventListener("load", sendHandshake);
  handshakeTimer = setInterval(sendHandshake, 400);
  sendHandshake();

  function cleanup() {
    if (handshakeTimer) { clearInterval(handshakeTimer); handshakeTimer = null; }
    try { es.close(); } catch (_) {}
  }
  window.addEventListener("pagehide", cleanup);
  window.addEventListener("beforeunload", cleanup);
})();`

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
	cleanURL, err := engine.ParseURL(rawURL)
	if err != nil {
		return err
	}
	if strings.TrimSpace(ytdlpBin) == "" {
		return engine.ErrMissingBinary
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}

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
