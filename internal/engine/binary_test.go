package engine

import (
	"context"
	"testing"

	"github.com/seiortech/mtools-sdk/bindiscover"
)

type fakeDiscoverer struct {
	gotSpec bindiscover.Spec
	cands   []bindiscover.Candidate
}

func (f *fakeDiscoverer) Discover(_ context.Context, spec bindiscover.Spec) []bindiscover.Candidate {
	f.gotSpec = spec
	return f.cands
}

func TestDiscoverYTDLPAndFFmpegWith(t *testing.T) {
	fd := &fakeDiscoverer{
		cands: []bindiscover.Candidate{
			{Path: "/usr/local/bin/yt-dlp", Source: bindiscover.SourceHomebrew, Version: "2025.01.15"},
		},
	}
	cands := DiscoverYTDLPWith(context.Background(), fd, "/custom/yt-dlp", "/shared", "/data", true)
	if len(cands) != 1 || cands[0].Version != "2025.01.15" {
		t.Fatalf("unexpected yt-dlp candidates: %+v", cands)
	}
	if len(fd.gotSpec.Names) != 1 || fd.gotSpec.Names[0] != "yt-dlp" {
		t.Fatalf("expected Names=[yt-dlp], got %v", fd.gotSpec.Names)
	}
	if len(fd.gotSpec.VersionArgs) != 1 || fd.gotSpec.VersionArgs[0] != "--version" {
		t.Fatalf("expected VersionArgs=[--version], got %v", fd.gotSpec.VersionArgs)
	}

	fd2 := &fakeDiscoverer{
		cands: []bindiscover.Candidate{
			{Path: "/usr/local/bin/ffmpeg", Source: bindiscover.SourceSystem, Version: "7.1"},
		},
	}
	ffCands := DiscoverFFmpegWith(context.Background(), fd2, "", "/shared", "/data", true)
	if len(ffCands) != 1 || ffCands[0].Version != "7.1" {
		t.Fatalf("unexpected ffmpeg candidates: %+v", ffCands)
	}
	if len(fd2.gotSpec.Names) != 1 || fd2.gotSpec.Names[0] != "ffmpeg" {
		t.Fatalf("expected Names=[ffmpeg], got %v", fd2.gotSpec.Names)
	}
	if len(fd2.gotSpec.VersionArgs) != 1 || fd2.gotSpec.VersionArgs[0] != "-version" {
		t.Fatalf("expected VersionArgs=[-version], got %v", fd2.gotSpec.VersionArgs)
	}
}
