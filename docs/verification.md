# Standalone release verification • 2026-12-15

## go-vod 0.2.0-dev

The host executable and its `config.json` live together in `.build`. Release
archives and SHA-256 checksums are in `.build/release`. The original checks
below predate the mapped proxy path change. The long-playback record identifies
the original binary by its hash.

The follow-up Windows tests covered `/http/` and `/https/` mapped sources,
local and API-supplied JSON, private base restrictions, signed query preservation,
and reading local files in the same location. The tests use a simulated HTTP Range
origin. Separate smoke checks decoded the first two seconds of HLS from a private
HTTP API and a public HTTPS origin. No private source URL or media is packaged.

A further Windows amd64 playback check used two remote mappings with local
JSON and custom HTTP ports. With a 256 MiB mapped metadata cache, a 1.20 GB
H.264/AAC asset (2,280 segments) returned the first master in 1.36 s versus
5.70 s before the changes. Its repeated master took 0.19 s versus 6.25 s.
Its first, middle and final TS segments matched the previous executable by
SHA-256. A second, video-only H.264 asset (1,399 segments) returned a master
in 2.28 s and a repeat in 0.22 s. FFmpeg decoded the first two seconds of both
HLS streams. These are individual measurements on live origins with uncontrolled
upstream caches. They do not measure full playback or iOS behavior.

A previous build with segment storage enabled was tested against two HTTP origins with 4 s
nominal cuts, accurate durations, keyframe alignment, two prefetched segments,
a 60 s source probe interval and a 256 MiB metadata budget. With empty application
caches the two index requests took 2.146 s and 2.084 s. Repeats took 4.4 ms and
9.8 ms. These are single observations on variable-speed sources. In the first
145 visible video durations for each reference, 141/145 and 145/145 matched to
the millisecond. Four differences were 1 ms due to cumulative boundary rounding.
FFprobe verified keyframes at the start of the first and fifth listed segments
of each video and FFmpeg decoded those four segments. After restarting the test
process, six disk cache hits were observed in that earlier build.

The current build generates segments on demand. The playback tests repeat HLS,
DASH, HDS and MSS segment requests and verify that only the playlist enters the
response cache. A mapped HTTP Range test verifies that the second request reads
media bytes again, while the source probe and metadata index remain reusable.
The live test checks repeated notifications and independent playlist caching.

The executable selects a single `config.json`. The shipped example is independent
of any proxy, database or external mapping service. The side-by-side test uses
the pinned C service only as a reference on a separate loopback port. All
generated fixtures are synthetic.

| Check | Result and scope |
|---|---|
| [Windows amd64 tests](results/standalone-windows.log) | `CGO_ENABLED=0 go test -count=1 ./...` and `go vet ./...` passed. The shipped configuration and the previous profiles passed `--check`. CLI subprocess tests verified sibling configuration priority, invalid keys and certificate-backed HTTPS. |
| [Linux amd64 tests](results/standalone-linux-race.log) | `go test -race -count=1 ./...` passed in an isolated Docker container. |
| [C comparison](results/standalone-comparison.json) | 12 of 12 HTTP statuses matched, including missing media. HLS media playlist semantics, normalized DASH timeline, six DASH version and delay combinations, sprite VTT and volume CSV passed. HLS and DASH each matched 200 decoded frames, 376 audio packets, decoded PCM and packet timing to within 22 microseconds on the 8-second fixture. |
| [Long HLS test](results/long-playback.json) | 10 h 15 min, 9,225 segments. FFmpeg decoded five selected segments at the start, 5 h, 8 h, 10 h and the end. The repeated 64×48, 5 fps source contains silent 8 kHz AAC. The last TS audio track was 224 ms longer than its video track. This samples seek points only. |
| Router | Longest matching location, URL selectors, local, mapped and HTTP Range sources, aliases, 32 concurrent requests across two HLS containers, direct URL redirects, DASH and HLS decoding against a simulated signed origin, config inheritance, status and cache reset. |
| Packaging | Built with `CGO_ENABLED=0` for Linux, Windows and macOS, both amd64 and arm64. Executed the Windows amd64 binary and the Linux amd64 binary in Docker. On Linux, FFmpeg decoded local and mapped HLS, DASH and progressive MP4 through the binary, which shut down on SIGTERM. No native run of the other four binaries in this release. |

See [the 124-name matrix](directives.md) for 111 implemented, 12 partial and
one excluded directive. These counts describe option handling. The C test used
`scripts/oracle/config.json` and a 1-second target with keyframe alignment.
The server ships with the generic 10-second defaults. Test client MIME types for
health and missing files differ, and the TS MIME type differs in letter case.
Some manifest and media bytes differ. FFmpeg probes do not establish actual iOS
playback or hardware decoder behavior. External DRM provisioning, the user's
private origin, player authorization, production concurrency and the complete
media catalog were outside this run. The report's latency numbers are from
different runtimes and cannot establish a throughput advantage.

The `max_index_bytes` setting now exposes the parser's index budget. For long
files configure this together with `vod_max_frame_count`. Progressive sample
tables use append operations, tested with 30,000 alternating durations and
signed offsets. Large files still incur per-request metadata costs.

---

# Historical verification • 2026-11-06

The following evidence is for the previous 0.1.0-dev build. The build metadata,
checksums and earlier implementation limitations below refer to that version.

## References and environment

- C: `vdohide/nginx-vod-module` at
  `1d1c3b33a442218f603dc47c630b7fb9526fda78`; the checkout remains unchanged.
- Fork review: `dio-az/nginx-vod-module` at
  `c739a51a70a5c64e2f92927f4f401e25f385cac8`, plus explicitly pinned fixes in
  [fork-fixes.md](fork-fixes.md). Product additions/removals were not adopted.
- Build: Go 1.25.5, version `0.1.0-dev`, commit label `uncommitted`.
  The new project has no Git commit yet. Dependencies are pinned in `go.sum`.
- Host: Windows amd64, Intel Core Ultra 9 275HX; FFmpeg nightly 2025-09-24.
- Linux: Docker Desktop, Debian bookworm amd64, Go 1.25.5 and FFmpeg 5.1.9.
  The C oracle uses NGINX 1.26.3 and Debian FFmpeg libraries.
- Fixtures use generated test patterns/audio. No customer content or credentials
  were copied into the project or release archives.

## Automated results

| Check | Result | Evidence |
|---|---|---|
| Windows `go test -count=1 -json ./...` | 172 passing test/subtest entries, 5 optional skips, no failures | [windows-tests.json](results/windows-tests.json) |
| Linux `go test -race -count=1 ./...` | All packages pass, no race reports | [linux-race.log](results/linux-race.log) |
| `go vet ./...` | Pass | [go-vet.log](results/go-vet.log) |
| Final binary versus C | All comparison assertions pass | [comparison.json](results/comparison.json) |
| Six target builds | Pass, all `CGO_ENABLED=0` | [cross-build.log](results/cross-build.log), [binary-build-info.json](results/binary-build-info.json) |
| Windows/Linux HTTP and Range smoke | Pass; Linux arm64 is emulated | [platform-smoke.json](results/platform-smoke.json) |
| MP4 parser fuzzing | 1,376,790 executions, no failure | [media-fuzz-windows.log](results/media-fuzz-windows.log) |
| Dynamic mapping fuzzing | 1,472,403 executions, no failure | [dynamic-mapping-fuzz-windows.log](results/dynamic-mapping-fuzz-windows.log) |
| Mapping JSON fuzzing | 333,799 executions, no failure | [mapping-fuzz-linux.log](results/mapping-fuzz-linux.log) |
| Subtitle fuzzing | 258,574 executions, no failure | [subtitles-fuzz-linux.log](results/subtitles-fuzz-linux.log) |

The fuzz runs were short smoke campaigns (about 15 seconds each), not exhaustive
security certification. `windows-tests.json` counts subtests as individual entries.
Optional skips are the separately enabled C media, volume, CBCS and SAMPLE-AES
oracles, plus direct FFmpeg SAMPLE-AES playback. The oracle checks were run
separately; direct FFmpeg SAMPLE-AES playback remains unavailable in this environment.

The historical log `results/historical-pts-expectation-failure.log` is retained
for traceability. It predates correcting the test's expectation to match C's
historical double presentation-delay behavior for DASH x1. The current full test
run and final C comparisons pass; that historical log is not a current failure.

## Media and protocol evidence

The final C comparison uses an eight-second AVC/AAC source with B-frames. Both HLS
and DASH decode to the same 200 video frame hashes and 770,048 bytes of PCM as C.
All 376 AAC packets and video packets have matching absolute PTS, DTS and duration
within the comparison's 22-microsecond timescale tolerance. PCM SHA-256 is
`3c31dd3acd28d451017fc0ce9fc9f6087686d92512499e04664dea4ba6191021`.

HLS media playlist semantics, normalized DASH periods/timelines/URLs, sprite VTT,
and volume-map CSV match. DASH x1/x2/x3 fragment brands, decode times, composition
offsets, sizes and durations match with and without `p90000` presentation delay.
HDS/MSS manifest and thumbnail/sprite JPEG endpoints return the expected status
and MIME types. Endpoint success alone is not recorded as manifest or pixel parity.

Additional tests independently decode HDS FLV payloads, MSS fragments, AV1 WebM,
VP9/Opus WebM, CENC, MPEG-TS I-frame ranges and DASH URL versions. They inspect HDS
bootstrap/AFRA/trun offsets, SMPTE-TT cue XML, subtitle headers, discontinuities,
per-clip codec changes, original track/sequence indices and per-sequence DRM.
See [compatibility.md](compatibility.md) for the input/output matrix.

Crypto tests include known AES vectors, random-access source decryption,
CENC/CBCS round trips and mock DRM upstreams. Direct C CBCS comparisons match
50 AVC and 94 AAC samples, and separately 50 HEVC and 95 AAC samples:
[AVC log](results/core-oracle-windows.log),
[HEVC log](results/hevc-cbcs-oracle-windows.log).
The MPEG-TS SAMPLE-AES comparison asserts equal counts and matching ciphertext
for a complete segment containing 50 AVC VCL NALs and 94 AAC frames, recorded in
[sampleaes-oracle-windows.log](results/sampleaes-oracle-windows.log).
Independent sample decryption/decode is exercised; installed FFmpeg cannot play
either C or Go SAMPLE-AES HLS directly, so no successful player result is claimed.

Image/audio tests cover thumbnail positioning and non-square pixels, sprite
coordinates and incomplete final pages, gain/rate/mix/silence, encoder priming,
and decoded-frame volume windows. Transcoded JPEG/AAC byte identity is not required.
The reference C image cannot perform filtered AAC encoding with its old S16
encoder interface and Debian's native AAC encoder. Go filter tests pass on both
Windows and Linux; this path was not compared successfully against that C image.

Robustness tests cover malformed and truncated sample tables, invalid ranges,
arithmetic/size limits, changed local/HTTP sources, source validators, upstream
timeouts, cancellation, cache concurrency and fallback proxy loops. Progressive
MP4 tests use a synthetic extent beyond 5 GiB to verify co64 and range reads
without allocating the complete file. This is not a multi-gigabyte real-media
soak test.

## Platform execution

| Target | Cross-build | Execution in this session |
|---|---|---|
| Windows amd64 | Pass | Native full tests, `--version`, `--check`, HTTP/Range and C comparison |
| Windows arm64 | Pass | Not run; no native runner available |
| Linux amd64 | Pass | Native Linux container, full race tests, CLI/HTTP/Range and benchmark |
| Linux arm64 | Pass | QEMU emulation: CLI/config check and HTTP/Range; no native hardware run |
| macOS amd64 | Pass | Not run; no native runner available |
| macOS arm64 | Pass | Not run; no native runner available |

Release archives contain the executable, configs, documentation, license and
attributions. The six archive checksums are now written to `.build/release/SHA256SUMS`. FFmpeg and real `.env`
files are excluded. Ordinary packaging was smoke-tested with transforms disabled
in an Alpine arm64 container that has no FFmpeg installed.

The GitHub workflows configure native Linux/Windows/macOS tests and gate tag
releases on them. They have not been executed on GitHub in this task. A three-OS
runner matrix does not establish native coverage of all six OS/CPU combinations.

## Performance measurement

[benchmark.json](results/benchmark.json) records cold application-cache, warm
serial and warm concurrent requests, throughput, latency, CPU and cgroup memory.
Both implementations ran in Linux containers on the same host, with one C worker
and Go `GOMAXPROCS=1`, 64 MiB metadata cache and 48 MiB response cache budgets.
Successful-request logging was disabled. Each endpoint's cold request followed
a service restart; the operating-system page cache remained warm.

Warm concurrent results (300 requests, concurrency 8):

| Endpoint | Server | Requests/s | p95 ms | CPU seconds | Current cgroup MiB |
|---|---|---:|---:|---:|---:|
| HLS manifest | C | 1,727 | 15.03 | 0.074 | 25.72 |
| HLS manifest | Go | 493 | 33.74 | 0.367 | 16.91 |
| HLS segment | C | 408 | 31.28 | 0.205 | 16.23 |
| HLS segment | Go | 507 | 33.36 | 0.357 | 17.06 |

This sample shows slower Go manifest handling and higher CPU consumption. It does
not establish equal performance or a general speedup. The historical Go build
cached complete segment responses. The table predates the removal of this cache.
TS packetization produces different body sizes. Docker port forwarding, the Python HTTP client,
short runs, and cgroup measurement helper processes affect these numbers.
The tiny fixture and a single cold request per endpoint are insufficient for
production capacity planning. Long videos, remote origins, sustained load and
mixed FFmpeg workloads still need deployment-specific measurements.

## Deliberate differences and remaining acceptance work

- A source track containing distinct `stsd` codec descriptions is rejected.
  Matching clear/protected pairs and codec changes between mapped clips work.
  The C parser's unsafe last-description behavior is not reproduced.
- MPEG-TS uses one-sample PES packetization and DTS interleaving. C's buffering,
  frame-alignment and stuffing knobs do not have byte-identical Go equivalents.
  Tested payloads and timing match; TS sizes/overhead differ.
- `/vod_status` exposes legacy cache metrics plus real request timing. It does
  not emulate every NGINX-internal operation's performance counter.
- NGINX configuration interpretation, TLS, public rewrites, access/rate rules
  and deployment-specific HTTP cache headers remain in the frontend.
- Real Widevine/FairPlay/PlayReady license acquisition, Adobe/Silverlight player
  interoperability, all unusual codec profiles and every HTTP error permutation
  have not been certified. DRM mocks and packet tests do not replace those checks.
- Native execution on the four untested CPU/OS combinations, production media
  regression and sustained workload comparison remain deployment acceptance
  work. Linux arm64 emulation is additional evidence, not native certification.
- Follow-up source inspection found a 512 MiB decoded-index budget, charged at
  192 bytes per sample across all tracks in one source. The service currently
  does not expose this override, so raising `max_frames` to five million alone
  does not admit a 10-hour 60 fps source with AAC audio. Large indexes also exceed
  the default metadata cache and are copied per request; progressive `stts`/`ctts`
  header construction has repeated copying for many runs. These are current
  implementation limits, not successful long-duration playback tests. The
  [Thai troubleshooting guide](troubleshooting.th.md) explains the calculations.

The source, build outputs and reproducible checks are delivered locally. Complete
production-equivalence acceptance is still pending the checks above. Follow
[configuration.md](configuration.md) and [reproduce.md](reproduce.md) to validate
on a spare port before switching the internal 8889 listener; retain C for rollback.
