package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/seiortech/mtools-plugin-youtube-advanced/internal/liveui"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func TestVersionMatchesManifest(t *testing.T) {
	mRaw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m pluginapi.Manifest
	if err := json.Unmarshal(mRaw, &m); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}
	if _, err := pluginapi.CompareVersions(m.Version, m.Version); err != nil {
		t.Fatalf("manifest version %q invalid: %v", m.Version, err)
	}
	if m.Version != pluginVersion {
		t.Fatalf("pluginVersion = %q, want manifest.json version %q", pluginVersion, m.Version)
	}
}

func TestManifestAndSurfacesValid(t *testing.T) {
	mRaw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest pluginapi.Manifest
	if err := json.Unmarshal(mRaw, &manifest); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}

	sRaw, err := os.ReadFile("surfaces.json")
	if err != nil {
		t.Fatal(err)
	}
	sSum := sha256.Sum256(sRaw)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	manifest.Platform = runtime.GOOS + "-" + runtime.GOARCH
	manifest.Publisher.PublicKey = base64.StdEncoding.EncodeToString(pub)
	manifest.Files = map[string]pluginapi.FileInfo{
		"bin/tool":      {SHA256: hex.EncodeToString(sSum[:]), Size: 1, Executable: true},
		"surfaces.json": {SHA256: hex.EncodeToString(sSum[:]), Size: int64(len(sRaw)), Executable: false},
	}

	packedRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pluginapi.DecodeManifest(packedRaw); err != nil {
		t.Fatalf("DecodeManifest failed: %v", err)
	}
	doc, err := pluginapi.DecodeSurfaces(sRaw, manifest)
	if err != nil {
		t.Fatalf("DecodeSurfaces failed: %v", err)
	}
	if len(doc.Tools) != 1 || doc.Tools[0].Live == nil || doc.Tools[0].Live.Mode != "tree" {
		t.Fatalf("expected live tree tool surface, got %+v", doc.Tools)
	}
}

func TestServeLiveRoundtrip(t *testing.T) {
	dir := t.TempDir()
	assetsDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MTOOLS_UI_ASSETS", assetsDir)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	app := liveui.NewApp(dir)
	defer func() { _ = app.Close(context.Background()) }()
	runner := &ytRunner{dataDir: dir, app: app}
	identity := pluginapi.InitializeResult{
		Protocol: pluginapi.Protocol,
		PluginID: "com.mtools.youtube-advanced",
		Version:  pluginVersion,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer outW.Close()
		done <- pluginapi.ServeLive(ctx, inR, outW, identity, runner, app)
	}()

	reader := bufio.NewReader(outR)
	send := func(id uint64, method string, params any) {
		raw, _ := json.Marshal(params)
		if err := pluginapi.WriteMessage(inW, pluginapi.Message{
			JSONRPC: "2.0",
			ID:      id,
			Method:  method,
			Params:  raw,
		}); err != nil {
			t.Fatalf("WriteMessage(%s): %v", method, err)
		}
	}

	// 1. initialize
	send(1, "initialize", pluginapi.InitializeParams{
		Protocol: pluginapi.Protocol,
		PluginID: "com.mtools.youtube-advanced",
		Version:  pluginVersion,
	})
	initResp, err := pluginapi.ReadMessage(reader)
	if err != nil || initResp.Error != nil {
		t.Fatalf("initialize failed: resp=%+v err=%v", initResp, err)
	}

	// 2. ui.open
	send(2, pluginapi.MethodUIOpen, pluginapi.UIOpenParams{
		Tool:     "youtube_advanced",
		Viewport: pluginapi.UIViewport{Width: 1000, Height: 700},
	})
	openResp, err := pluginapi.ReadMessage(reader)
	if err != nil || openResp.Error != nil {
		t.Fatalf("ui.open failed: resp=%+v err=%v", openResp, err)
	}
	tree, err := pluginapi.DecodeTree(openResp.Result)
	if err != nil {
		t.Fatalf("DecodeTree failed: %v", err)
	}

	// 3. ui.event (notification: ID == 0) -> expect ui.tree notification
	send(0, pluginapi.MethodUIEvent, pluginapi.UIEvent{
		Rev:   tree.Rev,
		Node:  "main_tabs",
		Kind:  pluginapi.UIEventSelect,
		Value: "queue",
	})
	msg, err := pluginapi.ReadMessage(reader)
	if err != nil {
		t.Fatalf("ReadMessage ui.tree: %v", err)
	}
	if msg.Method != pluginapi.MethodUITree {
		t.Fatalf("expected %s notification, got %q", pluginapi.MethodUITree, msg.Method)
	}
	nt, err := pluginapi.DecodeTree(msg.Params)
	if err != nil {
		t.Fatalf("DecodeTree notification failed: %v", err)
	}
	if nt.Rev <= tree.Rev {
		t.Fatalf("expected monotonic rev > %d, got %d", tree.Rev, nt.Rev)
	}

	// 4. ui.close -> triggers LiveUICloser cleanly
	send(0, pluginapi.MethodUIClose, pluginapi.UICloseParams{Tool: "youtube_advanced"})

	_ = inW.Close()
	if err := <-done; err != nil {
		t.Fatalf("ServeLive exited with error: %v", err)
	}
}
