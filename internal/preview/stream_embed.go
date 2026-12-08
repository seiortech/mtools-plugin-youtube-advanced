package preview

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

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
