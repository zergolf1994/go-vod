# Reproduce the reference tests

The C checkout is never modified. On Windows PowerShell, from this project:

```powershell
New-Item -ItemType Directory -Force .build/oracle | Out-Null
git -C D:/Dev/github/vdohide/nginx-vod-module archive --format=tar --output=D:/Dev/github/go-vod/.build/oracle/nginx-vod-module.tar 1d1c3b33a442218f603dc47c630b7fb9526fda78
Copy-Item scripts/oracle/Dockerfile,scripts/oracle/nginx.conf .build/oracle/
docker build -t go-vod-c-oracle:1d1c3b3 .build/oracle
powershell -ExecutionPolicy Bypass -File scripts/fixtures.ps1
docker run -d --name go-vod-oracle -p 127.0.0.1:18989:8080 --mount type=bind,source=D:/Dev/github/go-vod/testdata/generated,target=/media,readonly go-vod-c-oracle:1d1c3b3
```

Run `go run ./cmd --config scripts/oracle/config.json` from the project root in
a second terminal. The C container is only used for comparison. In a third
terminal run these checks.

```text
python scripts/compare.py --out docs/results/standalone-comparison.json
go test ./...
go vet ./...
go test -race ./...
```

`GO_VOD_ORACLE_URL=http://127.0.0.1:18989` enables the optional C volume-map
oracle test.

## Encryption ciphertext oracle

After building the pinned C image and generating `testdata/generated/av.mp4`,
start a separate reference container with the checked-in encryption configuration.
The `test` secret is a public synthetic test value and is not a deployment key.

```powershell
$oracleConfig = (Resolve-Path scripts/oracle/encryption.conf).Path
$oracleMedia = (Resolve-Path testdata/generated).Path
docker run -d --rm --name go-vod-sampleaes -p 127.0.0.1:18991:8080 --mount "type=bind,source=$oracleConfig,target=/opt/nginx/conf/nginx.conf,readonly" --mount "type=bind,source=$oracleMedia,target=/media,readonly" go-vod-c-oracle:1d1c3b3
$env:GO_VOD_SAMPLEAES_ORACLE = 'http://127.0.0.1:18991/hls/av.mp4'
go test ./internal/packager -run '^TestSampleAESCiphertextMatchesC$' -count=1 -v
$env:GO_VOD_CBCS_ORACLE = 'http://127.0.0.1:18991/cbcs/av.mp4'
go test ./internal/drm -run '^TestCBCSCiphertextMatchesLegacyC$' -count=1 -v
Remove-Item Env:GO_VOD_SAMPLEAES_ORACLE,Env:GO_VOD_CBCS_ORACLE
```

The MPEG-TS SAMPLE-AES test uses the same 1000 ms target and keyframe alignment
as C. The generated fixture has a 2000 ms GOP, so segment 1 is a complete 2000 ms
segment. The test requires equal Go/C counts and compares every VCL AVC NAL and
AAC frame ciphertext: currently 50 AVC NALs and 94 AAC frames. Its former 1000 ms
prefix-only comparison is no longer used. This checks encrypted elementary-stream
payloads, not identical transport packetization or player license acquisition.

The CBCS test parses the C initialization and first fragment and encrypts the
corresponding source samples in Go, comparing every C sample's ciphertext. It
supports a different source with `GO_VOD_CBCS_SOURCE` (an absolute local MP4 path)
and a matching `GO_VOD_CBCS_ORACLE` URL under `/cbcs/`. For example, generate a
synthetic HEVC fixture and run the same test:

```powershell
ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=128x72:rate=25:duration=2' -f lavfi -i 'sine=frequency=440:sample_rate=48000:duration=2' -c:v libx265 -pix_fmt yuv420p -g 50 -x265-params 'pools=2:frame-threads=1' -tag:v hvc1 -c:a aac -movflags +faststart -y testdata/generated/hevc.mp4
$env:GO_VOD_CBCS_SOURCE = (Resolve-Path testdata/generated/hevc.mp4).Path
$env:GO_VOD_CBCS_ORACLE = 'http://127.0.0.1:18991/cbcs/hevc.mp4'
go test ./internal/drm -run '^TestCBCSCiphertextMatchesLegacyC$' -count=1 -v
Remove-Item Env:GO_VOD_CBCS_SOURCE,Env:GO_VOD_CBCS_ORACLE
docker stop go-vod-sampleaes
```

The reference has a historical constant-IV metadata quirk: the initialization
can advertise zero while segment 1 encrypts with sequence IV 1. The oracle test
uses the actual fragment encryption convention. Passing these comparisons does
not certify the metadata quirk as interoperable. Direct SAMPLE-AES player decoding
is a separate opt-in test (`GO_VOD_SAMPLEAES_PLAYER=1`); the installed Windows
FFmpeg does not successfully decode the original C stream either.

For Linux race tests without a local Go/C toolchain, build `scripts/test.Dockerfile`
and mount this project at `/workspace`. The container's FFmpeg is independent of
the host FFmpeg, which also checks compatibility across different decoder versions.

The C image uses NGINX 1.26.3 and Debian bookworm FFmpeg libraries. Its native AAC
encoder cannot satisfy the old C S16 encoder interface, so C filtered AAC encoding
is not available in this image. Go audio filter tests run independently on both
Windows and Linux. Do not mistake this unavailable oracle path for a successful
C-versus-Go comparison.

Fixture generation uses public synthetic lavfi sources, not customer media.
Docker container names and ports above are test-only. Stop/remove only containers
created for this test when finished; they do not replace production listeners.
