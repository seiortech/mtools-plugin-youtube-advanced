# mtools-plugin-youtube-advanced

YouTube Advanced Downloader Live UI sidecar plugin for **mtools** (`com.mtools.youtube-advanced`).

## Features

- **Visual Filmstrip Trim Timeline**: Interactive storyboard filmstrip with IN/OUT grips, multi-clip cut list, and HD frame snapshots.
- **Stream & Format Selection**: Video/audio quality presets, SponsorBlock overlay, and subtitle chip selection.
- **Batch Queue & Presets**: Concurrent download queue with progress, cancellation, and reusable presets.

## Build & Package

```sh
CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o dist/bin/tool .
go run github.com/seiortech/mtools-sdk/cmd/mtools-plugin@v0.2.11 pack \
  -manifest manifest.json \
  -surfaces surfaces.json \
  -bin dist/bin/tool \
  -key /path/to/key.priv \
  -out dist/com.mtools.youtube-advanced.zip
go run github.com/seiortech/mtools-sdk/cmd/mtools-plugin@v0.2.11 verify \
  -bundle dist/com.mtools.youtube-advanced.zip
```

## CI/CD & Releases

- `.github/workflows/ci.yml`: Runs `go test -race ./...` and `CGO_ENABLED=0 go build` on pushes and pull requests to `master`.
- `.github/workflows/release.yml`: Manual `workflow_dispatch` (`publish_release` + `release_tag`). Requires the `MTOOLS_PLUGIN_PRIV_KEY` repository/organization secret, builds and signs bundles for `darwin-arm64`, `darwin-amd64`, `linux-amd64`, `linux-arm64`, `windows-amd64`, and `windows-arm64`, generates `SHA256SUMS.txt`, and publishes the GitHub Release.
