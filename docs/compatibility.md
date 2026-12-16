# Compatibility contract and evidence

The C baseline is commit `1d1c3b33a442218f603dc47c630b7fb9526fda78`.
Go serves the protocols directly. Only the C test runner needs NGINX. This document distinguishes
implemented paths from the evidence actually collected. Passing a fixture does
not establish equivalence for every possible media file or player.

## Runtime input matrix

The authoritative C registration is `ngx_http_vod_module.c:253–260`.

| Input | Go implementation | Verification |
|---|---|---|
| ISO BMFF / MP4 / QuickTime | Bounded ReaderAt parser; stts/ctts/stsc/stsz/stz2/stco/co64/stss, mdhd, edit lists, fragments, compressed cmov | Synthetic malformed tables, FFmpeg AVC/AAC B-frames, fragments, generated fixtures, fuzzing |
| WebVTT / SRT | UTF-8/UTF-16, cue IDs/settings, clipping and segmentation | Parser and cross-segment subtitle tests |
| DFXP / TTML | Inherited timing, paragraph/span/br text, frame/tick time, text flattened as in C | Timing, whitespace and XML tests |
| CAP | Binary caption reader | Synthetic captions and malformed input tests |
| Matroska / WebM input | **Not registered by this C snapshot; not accepted** | C registration contains a commented-out `mkv_format` |

WebM **output** in DASH is separate from WebM input. VP8/VP9/Opus/Vorbis tracks
must come from registered source formats. Embedded encrypted samples and whole-file
AES-CBC are read through Go decryption, including random-access reads.

The media model retains original sample-entry boxes while normalizing codec IDs.
It recognizes AVC, HEVC (including Dolby sample-entry aliases), AV1, VP8/VP9,
AAC, MP3, AC-3/E-AC-3, DTS, Opus, Vorbis, FLAC and subtitle sample entries.
Within one source MP4 track, distinct codec descriptions in `stsd` are rejected.
One description, or a matching protected/clear description pair, is supported.
Codec configuration changes between mapped clips are supported through per-clip
initializations. The C parser's unsafe last-description behavior is not copied.

Protocol-specific codec limits remain explicit: a recognized input codec is not
automatically a supported output in every protocol. FFmpeg fixture decoding
currently covers AVC/AAC, AV1, VP9/Opus and selected encrypted paths; unusual codec
profiles require additional real media validation.

## Service and timeline

| Capability | Implementation and evidence |
|---|---|
| Local, remote, mapped | Confined local paths; validated HTTP 206/Content-Range and ETag/Last-Modified; JSON mapping service and local mappings |
| Fallback / dynamic / source mapping | Context-bounded upstream calls with path/query escaping; mapping integration tests |
| Mapping model | sequences/clips, source/concat/dynamic/silence/rate/gain/mix, reference tracks, languages, labels, captions, live/event fields |
| URL selectors | `.urlset`, filename fN/sID sequence and vN/aN track selectors, original indices, cN, iN, pN, xN; path clipFrom/clipTo/tracks/lang/shift/speed; path `tracks` also accepts subtitle sN |
| Timeline | Integer timescales, PTS/DTS, keyframes, last_short/last_long/last_rounded, bootstrap, clip gaps and discontinuities |
| Live | Stable numbering, availability window, segment base time, event/endlist and presentation end |
| Metadata/mapping/response caches | Separate byte-bounded LRU caches; source-version identity, context-aware metadata gate, reader rebinding |
| Progressive MP4 | Lazy sample extents; GET/HEAD/Range, co64 and extended mdat for large files; no whole-file buffering |
| Cancellation/limits | HTTP timeout/context propagation; metadata/sample/count/response limits; bounded FFmpeg jobs and temporary output |

Actual extraction timelines and estimated manifest timelines are separate, as
in C. A sparse GOP can produce segment URLs 1,3,5,7 rather than compact 1,2,3,4.
DASH preserves C-style zero-duration timeline entries for sparse numbering with
the default SegmentTimeline format. Explicit SegmentList configuration uses
individual segment URLs. These paths are checked against the C fixture.

## Protocol and encryption matrix

| Protocol | Implemented outputs | Evidence |
|---|---|---|
| HLS | MPEG-TS/fMP4, master/media playlists, alternate audio/subtitles, I-frame MPEG-TS byte ranges, discontinuities, event/live | HTTP playback, independent segment and I-frame decode, C manifest comparison |
| DASH | MPD SegmentTimeline/SegmentTemplate/SegmentList, per-track timelines, multi-period clips, MP4/WebM, WebVTT/SMPTE-TT | HTTP playback; MP4/WebM decode; SMPTE-TT ffprobe + cue XML; sparse timeline tests |
| HDS | F4M, ABST/ASRT/AFRT, F4F with FLV and optional MOOF | Bootstrap parsing; all trun offsets compared with source payload; FLV decode |
| MSS | Manifest, encoded bitrate selectors, PIFF fragments/tfxd, TTML | XML and fragment structure; independent decode; original-index routing tests |
| Encryption | AES-128 CBC, MPEG-TS SAMPLE-AES, CENC, CBCS, encrypted WebM, source decryption | NIST vectors, source random access, encrypted sample round trips; direct CENC FFmpeg decode |
| DRM metadata | Existing upstream key/KID/PSSH contract, PlayReady data and clear-lead descriptions | Mock upstream, clear-lead and protected-init tests |

MPEG-TS SAMPLE-AES AVC/AAC ciphertext is compared directly against the pinned C
oracle for a complete keyframe-aligned segment. The test requires equal frame
counts and compares all 50 AVC VCL NALs and 94 AAC frames in the fixture.
The installed FFmpeg HLS decoder cannot decode either implementation's
SAMPLE-AES output directly; this is not recorded as a passing player test.
Independent sample decryption and decode pass. Real Widevine/FairPlay/PlayReady
license acquisition and Adobe/Silverlight player integration require the existing
provider/player environment and have not been exercised here.

Encrypted HLS I-frame playlists are rejected by the C baseline too. C also rejects
fMP4 I-frame playlists; the default compatibility contract concerns MPEG-TS ranges.

## Images and decoded audio

FFmpeg processes receive only a job-scoped loopback URL. Go supplies selected
sample extents and encryption is removed before data reaches the process. Process
arguments never contain origin credentials. Processes run without a shell, with
concurrency limits, deadlines, cancellation, bounded output and cleanup.

- Thumbnail selection uses integer source timestamps and honors accurate/non-accurate
  positioning; fork-derived SAR sizing is explicitly documented in `fork-fixes.md`.
- Sprites retain one-based pages, 6×6 default tiles, one-second intervals and
  final-page row sizing. JPEG and VTT endpoints are independent of existing
  pre-generated sprites served by the public proxy.
- Rate/gain/mix/silence use the configured native AAC encoder or `libfdk_aac`.
  Encoder delay is removed from the returned timeline. Encoded bytes can differ
  between encoders and FFmpeg versions.
- Volume map consumes decoded frames and their timestamps, computes RMS windows,
  and emits C-compatible CSV. It does not use `volumedetect`.

## Configuration boundary

See [the inventory](directives.md) for every C option and its Go equivalent.
The default listener reads `config.json`, supports HTTPS, prefix routing, CORS,
redirects, HTTP cache policies and optional mapped HLS aliases. An external proxy
is optional. The application does not interpret nginx.conf, regex locations,
arbitrary rewrite rules or NGINX modules. Viewer authorization, request limits
and certificate issuance remain deployment responsibilities.

Legacy DASH x1/x2/x3 variants have raw box timing, composition-offset and decoding
tests, including C's historical pN presentation-delay behavior.
HTTP status parity beyond the exercised fixtures is not yet exhaustively certified.

The complete acceptance criteria include production workload tests and all native
platforms. The collected results and unexecuted checks are in `verification.md`.
