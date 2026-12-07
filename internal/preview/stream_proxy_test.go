package preview

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStreamProxyRangeHeadHeadersAndClear(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789ABCDEF"), 128) // 2048 bytes
	var gotUA, gotReferer string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "sample.mp4", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	defer upstream.Close()

	px := NewStreamProxy(nil)
	defer px.Close(context.Background())

	localURL, err := px.SetSource(upstream.URL+"/video.mp4", map[string]string{
		"User-Agent":    "yt-dlp-proxy-test",
		"Referer":       "https://www.youtube.com/",
		"Authorization": "should-not-forward",
	}, "", ".mp4")
	if err != nil {
		t.Fatalf("SetSource failed: %v", err)
	}
	if !strings.HasPrefix(localURL, "http://127.0.0.1:") || !strings.HasSuffix(localURL, "/stream.mp4") {
		t.Fatalf("unexpected localURL: %q", localURL)
	}

	// 1. HEAD request
	headReq, _ := http.NewRequest(http.MethodHead, localURL, nil)
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		t.Fatalf("HEAD failed: %v", err)
	}
	headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK || headResp.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("unexpected HEAD status/headers: %d %+v", headResp.StatusCode, headResp.Header)
	}

	// 2. Range request (206 Partial Content) + header forwarding
	rngReq, _ := http.NewRequest(http.MethodGet, localURL, nil)
	rngReq.Header.Set("Range", "bytes=10-25")
	rngResp, err := http.DefaultClient.Do(rngReq)
	if err != nil {
		t.Fatalf("Range GET failed: %v", err)
	}
	body, _ := io.ReadAll(rngResp.Body)
	rngResp.Body.Close()
	if rngResp.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", rngResp.StatusCode)
	}
	if string(body) != string(payload[10:26]) {
		t.Fatalf("range body mismatch: got %q, want %q", string(body), string(payload[10:26]))
	}
	if gotUA != "yt-dlp-proxy-test" || gotReferer != "https://www.youtube.com/" {
		t.Fatalf("expected forwarded headers, got UA=%q Referer=%q", gotUA, gotReferer)
	}

	// 3. Invalid token returns 404
	badURL := strings.Replace(localURL, "/1/stream.mp4", "/999/stream.mp4", 1)
	badResp, err := http.Get(badURL)
	if err != nil {
		t.Fatalf("bad rev GET failed: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for stale rev, got %d", badResp.StatusCode)
	}

	// 4. Clear() invalidates active URL
	px.Clear()
	clearedResp, err := http.Get(localURL)
	if err != nil {
		t.Fatalf("cleared GET failed: %v", err)
	}
	clearedResp.Body.Close()
	if clearedResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after Clear(), got %d", clearedResp.StatusCode)
	}
}

func TestStreamProxyHLSRewriteAndEmbedHTML(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "yt-dlp/hls-proxy" {
			http.Error(w, "missing UA", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/master.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=800000\nmedia/720.m3u8?token=abc\n"))
		case "/media/720.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:4.0,\nseg0.m4s\n"))
		case "/media/init.mp4":
			_, _ = w.Write([]byte("INITDATA"))
		case "/media/seg0.m4s":
			_, _ = w.Write([]byte("SEGDATA0"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	px := NewStreamProxy(nil)
	defer px.Close(t.Context())

	localM3U8, err := px.SetSource(upstream.URL+"/master.m3u8", map[string]string{
		"User-Agent": "yt-dlp/hls-proxy",
	}, "", ".m3u8")
	if err != nil {
		t.Fatalf("SetSource m3u8 failed: %v", err)
	}

	resp, err := http.Get(localM3U8)
	if err != nil {
		t.Fatalf("GET master m3u8 failed: %v", err)
	}
	masterBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for master m3u8, got %d", resp.StatusCode)
	}
	master := string(masterBytes)
	if !strings.Contains(master, "/seg/1.m3u8") {
		t.Fatalf("expected rewritten sub-playlist path, got:\n%s", master)
	}

	// Fetch rewritten sub-playlist.
	baseOrigin := localM3U8[:strings.Index(localM3U8, "/s/")]
	subResp, err := http.Get(baseOrigin + strings.TrimSpace(strings.Split(master, "\n")[2]))
	if err != nil {
		t.Fatalf("GET sub m3u8 failed: %v", err)
	}
	subBytes, _ := io.ReadAll(subResp.Body)
	subResp.Body.Close()
	sub := string(subBytes)
	if !strings.Contains(sub, `URI="/s/`) || !strings.Contains(sub, `.mp4"`) || !strings.Contains(sub, `.m4s`) {
		t.Fatalf("expected rewritten EXT-X-MAP and segment paths, got:\n%s", sub)
	}

	// Unknown segment ID must return 404 (no open-proxy SSRF).
	seg404, err := http.Get(strings.Replace(localM3U8, "/stream.m3u8", "/seg/9999.ts", 1))
	if err != nil {
		t.Fatalf("GET unknown segment failed: %v", err)
	}
	seg404.Body.Close()
	if seg404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown segment, got %d", seg404.StatusCode)
	}

	// Embed endpoint: invalid ID rejected, valid ID served with CSP.
	if _, err := px.SetEmbedVideoID("bad-id"); err == nil {
		t.Fatal("expected invalid YouTube video ID to be rejected")
	}
	embedURL, err := px.SetEmbedVideoID("dQw4w9WgXcQ")
	if err != nil {
		t.Fatalf("SetEmbedVideoID failed: %v", err)
	}
	eResp, err := http.Get(embedURL)
	if err != nil {
		t.Fatalf("GET embed.html failed: %v", err)
	}
	eBody, _ := io.ReadAll(eResp.Body)
	eResp.Body.Close()
	if eResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for embed.html, got %d", eResp.StatusCode)
	}
	if !strings.Contains(eResp.Header.Get("Content-Security-Policy"), "youtube-nocookie.com") ||
		!strings.Contains(eResp.Header.Get("Content-Security-Policy"), "script-src 'self'") ||
		!strings.Contains(eResp.Header.Get("Content-Security-Policy"), "connect-src 'self'") {
		t.Fatalf("expected CSP header on embed.html, got %q", eResp.Header.Get("Content-Security-Policy"))
	}
	if !strings.Contains(string(eBody), "https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ?enablejsapi=1") {
		t.Fatalf("expected youtube-nocookie iframe with enablejsapi=1 in embed.html, got:\n%s", string(eBody))
	}
	if !strings.Contains(string(eBody), "/bridge.js") {
		t.Fatalf("expected bridge.js script tag in embed.html, got:\n%s", string(eBody))
	}
	if !strings.Contains(string(eBody), `allow="autoplay;`) {
		t.Fatalf("expected allow=\"autoplay;\" attribute on iframe, got:\n%s", string(eBody))
	}
}

func TestStreamProxySplitHLSMasterAndAudioSegments(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video.m3u8":
			if r.Header.Get("Referer") != "https://vid.example/" {
				http.Error(w, "bad vid referer", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-MAP:URI=\"/vinit\"\n#EXTINF:4.0,\n/vseg0\n"))
		case "/audio.m3u8":
			if r.Header.Get("Referer") != "https://aud.example/" {
				http.Error(w, "bad aud referer", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-MAP:URI=\"/ainit\"\n#EXTINF:4.0,\n/aseg0\n"))
		case "/vseg0":
			if r.Header.Get("Referer") != "https://vid.example/" {
				http.Error(w, "bad vseg referer", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("VSEG0"))
		case "/aseg0":
			if r.Header.Get("Referer") != "https://aud.example/" {
				http.Error(w, "bad aseg referer", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("ASEG0"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	px := NewStreamProxy(nil)
	defer px.Close(t.Context())

	// Non-paired source must return 404 on /audio.m3u8.
	plainURL, err := px.SetSource(upstream.URL+"/video.m3u8", map[string]string{"Referer": "https://vid.example/"}, "", ".m3u8")
	if err != nil {
		t.Fatalf("SetSource failed: %v", err)
	}
	plainAudResp, err := http.Get(strings.Replace(plainURL, "/stream.m3u8", "/audio.m3u8", 1))
	if err != nil {
		t.Fatalf("GET non-paired audio.m3u8 failed: %v", err)
	}
	plainAudResp.Body.Close()
	if plainAudResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on /audio.m3u8 for non-paired source, got %d", plainAudResp.StatusCode)
	}

	// Paired video+audio HLS source.
	masterURL, err := px.SetSourceWithAudio(
		upstream.URL+"/video.m3u8",
		map[string]string{"Referer": "https://vid.example/"},
		"",
		".m3u8",
		&StreamAudioSpec{
			URL:       upstream.URL + "/audio.m3u8",
			Headers:   map[string]string{"Referer": "https://aud.example/"},
			Width:     1280,
			Height:    720,
			Bandwidth: 1928000,
		},
	)
	if err != nil {
		t.Fatalf("SetSourceWithAudio failed: %v", err)
	}
	headReq, _ := http.NewRequest(http.MethodHead, masterURL, nil)
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		t.Fatalf("HEAD master failed: %v", err)
	}
	headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on HEAD master, got %d", headResp.StatusCode)
	}

	mResp, err := http.Get(masterURL)
	if err != nil {
		t.Fatalf("GET master failed: %v", err)
	}
	mBody, _ := io.ReadAll(mResp.Body)
	mResp.Body.Close()
	master := string(mBody)
	if !strings.Contains(master, `#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio"`) ||
		!strings.Contains(master, `/audio.m3u8`) ||
		!strings.Contains(master, `RESOLUTION=1280x720`) ||
		!strings.Contains(master, `/video.m3u8`) {
		t.Fatalf("unexpected synthesized master playlist:\n%s", master)
	}

	baseOrigin := masterURL[:strings.Index(masterURL, "/s/")]
	vResp, err := http.Get(strings.Replace(masterURL, "/stream.m3u8", "/video.m3u8", 1))
	if err != nil {
		t.Fatalf("GET video.m3u8 failed: %v", err)
	}
	vBody, _ := io.ReadAll(vResp.Body)
	vResp.Body.Close()
	vLines := strings.Split(strings.TrimSpace(string(vBody)), "\n")
	vSegPath := vLines[len(vLines)-1]
	if !strings.HasSuffix(vSegPath, ".m4s") {
		t.Fatalf("expected extensionless fMP4 video segment rewritten as .m4s, got %q", vSegPath)
	}

	aResp, err := http.Get(strings.Replace(masterURL, "/stream.m3u8", "/audio.m3u8", 1))
	if err != nil {
		t.Fatalf("GET audio.m3u8 failed: %v", err)
	}
	aBody, _ := io.ReadAll(aResp.Body)
	aResp.Body.Close()
	aLines := strings.Split(strings.TrimSpace(string(aBody)), "\n")
	aSegPath := aLines[len(aLines)-1]
	if !strings.HasSuffix(aSegPath, ".m4s") {
		t.Fatalf("expected extensionless fMP4 audio segment rewritten as .m4s, got %q", aSegPath)
	}

	vsResp, err := http.Get(baseOrigin + vSegPath)
	if err != nil {
		t.Fatalf("GET video segment failed: %v", err)
	}
	vsData, _ := io.ReadAll(vsResp.Body)
	vsResp.Body.Close()
	if string(vsData) != "VSEG0" {
		t.Fatalf("unexpected video segment data: %q", string(vsData))
	}

	asResp, err := http.Get(baseOrigin + aSegPath)
	if err != nil {
		t.Fatalf("GET audio segment failed: %v", err)
	}
	asData, _ := io.ReadAll(asResp.Body)
	asResp.Body.Close()
	if string(asData) != "ASEG0" || asResp.Header.Get("Content-Type") != "audio/mp4" {
		t.Fatalf("unexpected audio segment data/ct: %q %q", string(asData), asResp.Header.Get("Content-Type"))
	}
}

func TestStreamProxyEmbedBridgeCommandSSEAndStatePOST(t *testing.T) {
	px := NewStreamProxy(nil)
	gotCh := make(chan EmbedPlayerState, 4)
	px.SetEmbedStateHandler(func(st EmbedPlayerState) {
		gotCh <- st
	})

	embedURL, err := px.SetEmbedVideoID("dQw4w9WgXcQ")
	if err != nil {
		t.Fatalf("SetEmbedVideoID failed: %v", err)
	}
	rev := px.EmbedRev()
	if rev != 1 {
		t.Fatalf("expected EmbedRev 1, got %d", rev)
	}
	baseURL := strings.TrimSuffix(embedURL, "/embed.html")

	// 1. bridge.js serves JavaScript
	jsResp, err := http.Get(baseURL + "/bridge.js")
	if err != nil {
		t.Fatalf("GET bridge.js failed: %v", err)
	}
	jsBody, _ := io.ReadAll(jsResp.Body)
	jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK || !strings.Contains(jsResp.Header.Get("Content-Type"), "javascript") || len(jsBody) == 0 {
		t.Fatalf("unexpected bridge.js response: status=%d ct=%q len=%d", jsResp.StatusCode, jsResp.Header.Get("Content-Type"), len(jsBody))
	}

	// 2. Method guards & oversized state payload rejection
	badStateGet, err := http.Get(baseURL + "/state")
	if err != nil {
		t.Fatalf("GET /state failed: %v", err)
	}
	badStateGet.Body.Close()
	if badStateGet.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET /state, got %d", badStateGet.StatusCode)
	}
	badCmdPost, err := http.Post(baseURL+"/cmd", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /cmd failed: %v", err)
	}
	badCmdPost.Body.Close()
	if badCmdPost.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST /cmd, got %d", badCmdPost.StatusCode)
	}
	bigResp, err := http.Post(baseURL+"/state", "application/json", strings.NewReader(strings.Repeat("a", maxEmbedStateBytes+10)))
	if err != nil {
		t.Fatalf("oversized POST /state failed: %v", err)
	}
	bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for oversized /state, got %d", bigResp.StatusCode)
	}

	// 3. Valid POST /state delivers sanitized EmbedPlayerState
	stateResp, err := http.Post(baseURL+"/state", "application/json", strings.NewReader(`{"ready":true,"pos":12.5,"duration":120,"playing":true,"muted":false,"volume":1.5,"errorCode":150}`))
	if err != nil {
		t.Fatalf("POST /state failed: %v", err)
	}
	stateResp.Body.Close()
	if stateResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for valid POST /state, got %d", stateResp.StatusCode)
	}
	select {
	case st := <-gotCh:
		if !st.Ready || st.Pos != 12.5 || st.Volume != 1.0 || st.ErrorCode != 150 || st.Rev != rev {
			t.Fatalf("unexpected EmbedPlayerState: %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for EmbedPlayerState callback")
	}

	// 4. SSE /cmd receives commands and Close() terminates SSE immediately without 2s stall
	sseReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, baseURL+"/cmd", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /cmd SSE failed: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE headers: status=%d ct=%q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}

	reader := bufio.NewReader(sseResp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(firstLine, ": ok") {
		t.Fatalf("expected SSE : ok banner, got %q (err=%v)", firstLine, err)
	}
	_, _ = reader.ReadString('\n') // blank line

	if ok := px.SendEmbedCommand(EmbedCommand{Action: "seek", Value: 12.5}); !ok {
		t.Fatal("expected SendEmbedCommand to reach active SSE subscriber")
	}
	var dataLine string
	for i := 0; i < 4; i++ {
		line, rerr := reader.ReadString('\n')
		if rerr != nil {
			t.Fatalf("reading SSE command failed: %v", rerr)
		}
		if strings.HasPrefix(line, "data: ") {
			dataLine = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			break
		}
	}
	var gotCmd EmbedCommand
	if err := json.Unmarshal([]byte(dataLine), &gotCmd); err != nil || gotCmd.Action != "seek" || gotCmd.Value != 12.5 {
		t.Fatalf("unexpected SSE command payload: %q (%+v, err=%v)", dataLine, gotCmd, err)
	}

	// Close() must terminate the active SSE stream promptly (< 500ms).
	startClose := time.Now()
	if err := px.Close(context.Background()); err != nil {
		t.Fatalf("StreamProxy.Close failed: %v", err)
	}
	if elapsed := time.Since(startClose); elapsed > 500*time.Millisecond {
		t.Fatalf("StreamProxy.Close took too long with active SSE client: %v", elapsed)
	}
}
