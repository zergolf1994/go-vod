# go-vod

[คู่มือภาษาไทย](docs/manual.th.md) · [การตั้งค่า vod_*](docs/json-directives.md) · [ผลทดสอบ](docs/verification.md)

This standalone Go server implements the request paths and media packaging of
`nginx-vod-module` at `1d1c3b33a442218f603dc47c630b7fb9526fda78`.
It reads `config.json` and serves HTTP or HTTPS itself. No NGINX, database or
specific mapping service is required. Release binaries use `CGO_ENABLED=0`.

## Start

The Windows build writes `.build/go-vod.exe` and `.build/config.json` together.
Create the `media/` and `mappings/` directories in the project root and supply your own files.

```powershell
.\.build\go-vod.exe --check
.\.build\go-vod.exe
```

On Linux or macOS run `./.build/go-vod --check` and `./.build/go-vod`.
For a downloaded release, extract the archive and run `.\go-vod.exe` or
`./go-vod` beside its included `config.json`. Put a video in a new `media`
folder there. Open the HLS master in a compatible player, replacing
`movie.mp4` with your filename.

```text
http://127.0.0.1:8889/hls/movie.mp4/master.m3u8
http://127.0.0.1:8889/hls/movie.mp4/index-v1-a1.m3u8
http://127.0.0.1:8889/dash/movie.mp4/manifest.mpd
http://127.0.0.1:8889/hds/movie.mp4/manifest.f4m
http://127.0.0.1:8889/mss/movie.mp4/manifest
http://127.0.0.1:8889/thumb/movie.mp4/thumb-1000-w320.jpg
http://127.0.0.1:8889/sprite/movie.mp4/sprite.vtt
http://127.0.0.1:8889/sprite/movie.mp4/sprite-1.jpg
http://127.0.0.1:8889/volume_map/movie.mp4/volume_map.csv
http://127.0.0.1:8889/pd/movie.mp4
```

Enable `transforms: true` and install FFmpeg for the image/audio endpoints.
Use `ffmpeg_path` to choose its executable. `--check` verifies enabled capabilities.
No source URL or origin credentials are passed to FFmpeg. It reads through a
job-scoped authenticated loopback bridge backed by Go's selected media samples.

## Configuration

Run without flags to load `config.json` next to the executable, then in the
working directory if absent. Relative paths resolve from the folder containing
the discovered file. Local builds seed `.build/config.json` only when missing.
The local defaults point to `../media` and `../mappings` in the project.
Release archives use `./media` and `./mappings` relative to their own config.
With an explicit `--config FILE`, paths resolve from the working directory as in
earlier releases. Restart the process after edits. Environment variables override
root settings. Explicit location source modes, roots and upstream URLs remain scoped.
An optional `.env` file supplies missing environment variables only.
Unknown JSON properties and invalid configuration values fail startup.

Environment overrides: `LISTEN`, `PORT`, `VOD_MODE`, `MEDIA_ROOT`, `MAPPING_URL`,
`REMOTE_URL`, `FFMPEG_PATH`, `VOD_TRANSFORMS`, `LOG_PATH`, `DRM_URL`,
`VOD_SECRET_KEY`, `TEMP_DIR`, `LOG_LEVEL`, `VOD_MANIFEST_DURATION_POLICY`,
`VOD_PROXY_HEADER_NAME`, `VOD_PROXY_HEADER_VALUE`. A nonempty `PORT` takes
precedence over `LISTEN` and binds loopback. Leave `PORT` unset and use `LISTEN`
to bind a specific interface. Secrets should be supplied by the service environment.

The built-in defaults use local files, 10-second segments, `last_short`, estimated
manifest durations, automatic HLS container selection, I-frame playlists and
edit lists. The installation profile uses 4-second segments. Its mapped location
aligns keyframes, uses accurate durations and skips confirmed gaps of 500 ms or
more. The 256 MiB metadata cache uses a 365-day idle timeout and revalidates
sources after 60 seconds. The following example shows how to define locations.

```json
{
  "listen": "127.0.0.1:8889",
  "vod_mode": "local",
  "media_root": "./media",
  "locations": [
    {"location":"/content/", "vod":"hls", "alias":"./media"},
    {"location":"/remote/", "vod_mode":"remote", "vod_upstream_location":"https://storage.example.org/files"},
    {"location":"/mapped/", "vod_mode":"mapped", "mapping_url":"./mappings"}
  ]
}
```

- `/content/movie.mp4/master.m3u8` fixes the protocol to HLS.
- `/remote/dash/movie.mp4/manifest.mpd` reads the configured origin with HTTP Range.
- `/mapped/hls/sample.json/master.m3u8` reads a local JSON mapping. A mapping API
  base URL also works. Protect mappings as trusted server-side data.
- `/hls/movie.mp4/master.m3u8` still uses the root settings. Set `locations_only`
  to `true` to require a matching prefix. Longest directory prefix wins.
- The shipped loopback example also accepts `/remote/hls/master.m3u8?url=...`
  with a URL-encoded public media URL. Remove `allow_direct_url` before exposing
  it publicly. Restrict viewer access and upstream traffic for your deployment.
- Configure `tls_cert_file` and `tls_key_file` together for HTTPS. Check `/healthz`
  and `/vod_status?format=prom`. Use Ctrl+C or SIGTERM for graceful shutdown.

The generic configuration never selects the optional VdoHide preset.
To serve legacy HLS filenames under a mapped prefix enable `friendly_urls`
there. See [request examples](docs/manual.th.md), the [directive matrix](docs/directives.md)
and [advanced configuration](docs/configuration.md) for exact scope and differences.
The service reads JSON and does not interpret nginx.conf.

## Linux installation

See [the installation guide](docs/install.th.md) for the Thai guide. On a Linux host with systemd,
Bash, Python 3, curl, coreutils and util-linux, extract a trusted Linux archive
and run the following commands from the extracted directory.

```sh
sudo bash ./install.sh --binary ./go-vod
curl -fsS http://127.0.0.1:8889/healthz
```

For a published GitHub Release, `sudo bash ./install.sh` downloads the latest
build from `zergolf1994/go-vod`. Use `--repo OWNER/NAME` for a fork, or
`--version v0.0.1` to pin an available tag. The service starts automatically
and uses `/opt/go-vod/config.json`. Updates preserve it unless you request a
change. The installer checks the release hashes and ELF architecture, validates
the configuration as `go-vod` and attempts rollback on startup or health failure.
Use `--uninstall` to remove the unit and binary while keeping data and settings.

Keep `media/` and `mappings/` readable by the service. Only trusted operators
should write mapping files because this profile enables `mapping.allow_any_url`.
Remove that setting before switching to a mapping API. The `--public` option
disables the sample direct-URL route and status endpoint. Restrict access to
private media before binding to all IPv4 interfaces.

## Build and verify

Building from source requires Go 1.25.5 or later.

```text
go test ./...
go vet ./...
go test -race ./...
go run scripts/build.go -version v0.0.1
```

The race detector requires a supported native platform and C compiler; release
binaries themselves use `CGO_ENABLED=0`. FFmpeg-backed integration tests run
when FFmpeg is installed and otherwise report skips.

`build.bat` and `scripts/build.sh` invoke the same portable build script.
The local executable is `.build/go-vod.exe` on Windows and `.build/go-vod` on Unix.
Archives in `.build/release` cover Linux/Windows/macOS × amd64/arm64 and include
example configuration, LICENSE and NOTICE. `.build/release/SHA256SUMS` records
SHA-256 hashes for the six archives, the standalone Linux executables `linux` and
`linux-arm64`, `install.sh`, `install.txt` and the portable `config.json`.
Real `.env` files, sample media and FFmpeg are excluded.

Push a version tag such as `v0.0.1` to run Build & Release. One Linux runner
cross-compiles the six targets, checks the SHA-256 manifest, runs the Linux
amd64 binary with `--version` and `--check`, then publishes the assets.
The manual action accepts an existing tag and checks out that tag for the build.
Branch pushes and pull requests do not start any workflows.

Run `bash scripts/test-release.sh` after a build for additional packaging checks.
Use `sudo bash scripts/test-install.sh .build/release` only on a disposable,
clean Ubuntu amd64 host with systemd. It tests installation, upgrade, rollback
and removal. See `docs/verification.md` for earlier test results.

## Compatibility and scope of verification

The intended baseline includes legacy HDS/MSS and custom sprites. No codec or
format was added merely because it is mentioned by upstream; MKV is not enabled
because the reference C runtime does not register it. Only bug fixes are drawn
from the dio-az fork, not its new feature set or removals.

Transformed images/audio can differ by encoder and FFmpeg version. Comparisons
use decoded pixels, timestamps, channel layout, duration and playback; remuxed
sample payloads are preserved. Proprietary DRM license acquisition requires
your existing license provider; this application packages media and consumes
DRM metadata, and does not implement a license server.

Reference tests, compatibility evidence and remaining verification boundaries
are recorded in `docs/compatibility.md` and `docs/verification.md`.

Licensed under AGPL-3.0; see LICENSE and NOTICE.
