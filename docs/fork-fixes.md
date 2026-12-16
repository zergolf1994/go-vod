# Fork review and selected fixes

The compatibility baseline is the local VdoHide C revision
`1d1c3b33a442218f603dc47c630b7fb9526fda78`. The reviewed upstream fork is
[dio-az/nginx-vod-module](https://github.com/dio-az/nginx-vod-module), at
[`c739a51a70a5c64e2f92927f4f401e25f385cac8`](https://github.com/dio-az/nginx-vod-module/commit/c739a51a70a5c64e2f92927f4f401e25f385cac8)
on 2026-11-06. Its `v1.11.2` tag points to
[`32a5a918918ae90b07f73d943f74d3b1115d7cd9`](https://github.com/dio-az/nginx-vod-module/commit/32a5a918918ae90b07f73d943f74d3b1115d7cd9).

The Go implementation retains the local baseline's protocols and URL conventions.
The fork is used as a source of corrections, rather than as a replacement
compatibility baseline. These are corresponding Go implementations, not copied C
patches. Test names below are available in the repository.

| Correction | Fork source | Go evidence |
| --- | --- | --- |
| DASH subtitle MP4 responses use `application/mp4` | [0775ae6](https://github.com/dio-az/nginx-vod-module/commit/0775ae6bb81914e24b0afba6127329e440e916a6) | `internal/handlers/errors_test.go`, `TestLegacyMalformedStatusAndSubtitleSniffing`; actual SMPTE-TT initialization and fragments are checked by `TestDASHSMPTETextFragment`. |
| SIDX referenced size describes the actual following fragment | [c40e6fb](https://github.com/dio-az/nginx-vod-module/commit/c40e6fb4649266425190a53e90a1ecd953eeec94) | `TestDASHSIDX64SizeAndVersion` checks the declared size against the complete emitted `moof` + `mdat`. |
| Version-1 SIDX keeps a 16-bit reference count at the correct offset | [684e057](https://github.com/dio-az/nginx-vod-module/commit/684e057a543facfe016f892087e0f12421daf718) | `TestDASHSIDX64SizeAndVersion` exercises a presentation timestamp beyond 32 bits and checks the 52-byte box and reference count. |
| Preserve track language in MP4 `mdhd` | [25a6b79](https://github.com/dio-az/nginx-vod-module/commit/25a6b7908960d9af7cbcb8a0a9af7bde8789d90a) | `TestPartCodecAndTimestampPreparation` writes and independently parses a Thai-language initialization segment. |
| Thumbnail dimensions account for non-square pixels | [84aef52](https://github.com/dio-az/nginx-vod-module/commit/84aef52179a78da08a664e069c4e33df47dc2e33) | `TestAnamorphicSourceThumbnail` uses a real anamorphic MP4; `TestThumbnailPixelAspectRatio` checks output dimensions. |
| Thumbnail frame selection uses decoded presentation timing | [f622ecf](https://github.com/dio-az/nginx-vod-module/commit/f622ecf95ef342087160d797c1e3ab8de3653d22) | `TestThumbnailClosestKeyframe` and the transform timestamp/selection tests exercise the Go selection path. This is not a claim that every FFmpeg version produces identical JPEG bytes. |

Several C memory-management fixes have different counterparts in Go. The
[STTS iterator correction](https://github.com/dio-az/nginx-vod-module/commit/a3d36ed8275db78943c9c090467e2272ff206002)
and [size-multiplication hardening](https://github.com/dio-az/nginx-vod-module/commit/8712e4b9121683e648ee11d7a439ffc66df643bc)
are addressed through bounded table parsing, checked arithmetic, sample limits,
and wide timeline fields. `TestParseLimitsAndTruncation`, `TestSegmentFrameLimit`,
and `TestTimelineResourceLimits` cover these boundaries; they are not reproductions
of every original C bug. HLS manifests use a growing string builder, so the C
[encryption-tag allocation estimate](https://github.com/dio-az/nginx-vod-module/commit/a7b313e4159aa06e729729349a4b8c18b1f572e1)
is not reused. Go's HTTP client generates HEAD requests and manages response
bodies; nginx-specific subrequest buffer ownership does not carry over.

The fork also changes product behavior. Its removal of HDS/MSS, AES-128 key
handling, CAP input, and some muxed outputs is **not adopted**. Go keeps those
baseline features. Fork additions such as DASH AV1/VP9/Opus in fragmented MP4,
fMP4 I-frame encryption extensions, and replacement JSON naming conventions are
outside this port's compatibility scope. Baseline DASH AV1/VP8/VP9/Opus/Vorbis
outputs use WebM; `TestDASHAV1UsesLegacyWebM` and
`TestWebMIndependentDecode` decode real generated media.

The reviewed fork also contains changes to aligned-clip duration and bitrate
reporting. This repository does not claim those exact fork regressions are proven
by the current tests. The Go implementation has its own keyframe, VFR, accurate
segment-duration and manifest bitrate paths; equivalence for a particular fork
correction requires a fixture reproducing that correction.

For baseline comparisons, `scripts/compare.py` checks HLS and DASH decoded video,
decoded PCM, absolute packet PTS/DTS, playlists, and normalized DASH timelines
against the pinned C server. It separately compares x1/x2/x3 fragment brands,
decode times, trun versions, sample sizes, composition offsets and durations.
`TestDASHLegacyVersionTimelines` independently decodes all three URL versions.
This establishes the exercised fixture behavior, not universal player or codec
certification. Deployment and verification limits are described in
`compatibility.md` and `verification.md`.
