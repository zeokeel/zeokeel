status: done

# PARITY — packages/attachment/attachment-local

DSH: `packages/attachment/attachment-local` (`@deepseek-ai/dsh-attachment-local` v0.2.3-alpha.3). Row registered; provides `attachments`.

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` (`LocalAttachmentStore`, the same Schemastery config and defaults, `Plugin`) |
| `src/store.ts` | `store.go` |
| `src/file-store.ts` | `file_store.go` |
| `src/image.ts` | `image.go` |
| `src/normalization.ts` | `normalization.go` |
| `src/encoding.ts` | `encoding.go` |
| `src/sharp.ts` encoders (lossy WebP / JPEG) | `encoding.go` (ladder) + `webp_lossy.go` (VP8 key frame, Go-only) + `webp_lossy_tables.go` (RFC 6386 tables) + `webp_encode.go` (lossless VP8L, used for the alpha plane and as the partition-limit fallback) |
| `src/request-image.ts` | `request_image.go` |
| `src/compression-limiter.ts` | `compression_limiter.go` |
| `src/sharp.ts` | `sharp.go` (comment only) + `raster.go` (Go-only pixel ops) |
| `tests/encoding.spec.ts` | `encoding_spec_test.go` (ladder order + limiter, all 6 cases) |
| `tests/image.spec.ts` | `image_spec_test.go` (all 7 cases) |
| `tests/normalization.spec.ts` | `normalization_spec_test.go` (all 17 cases, 19 invocations) |
| `tests/request-image.spec.ts` | `request_image_spec_test.go` (all 21 cases, 23 invocations) |
| `tests/file-store.spec.ts` | `file_store_spec_test.go` (all 18 cases) |
| `tests/index.spec.ts` | `index_spec_test.go` (all 7 cases, 9 invocations) |
| `tests/store.spec.ts` | `store_spec_test.go` (all 12 cases, 15 invocations) |
| Sharp-free fixtures | `fixtures_spec_test.go` (deterministic Go-generated sources: the spec's own xorshift32 noise, flat/gradient/synthetic-text/screenshot rasters, 16-bit RGB/RGBA PNG, EXIF-oriented JPEG, iCCP PNG, CMYK-marked JPEG, two-frame GIF) |
| Earlier hand-written tests | `store_test.go` (service-level cases), `webp_test.go` (libwebp samples in `testdata/`), `webp_lossy_test.go` (round trip, quantiser header, ladder, libwebp comparison) |

## Identical to DSH (shared home)

- Layout under `<home>/attachments/v1`: `objects/<aa>/<sha>`, `file-objects/<aa>/<sha>`, `files/<aa>/<sha>/<leaf>` (hard link), staging `tmp/<uuid>`. Directories are 0700 and objects 0400. Ancestor directories are fsynced up to a durable boundary. EEXIST deduplication verifies the digest. Display-name and `fileLeafName` sanitization match DSH.
- Verbatim files and pass-through images (clean, single-frame, 8-bit sRGB, within limits) keep the exact bytes, so they get the same ids as DSH.
- Request-image variant ids hash DSH's descriptor JSON (`request-image-v7`, tested against a Node-computed digest). The cache lives at `<home>/cache/attachments/request-images/<aa>/<hash>`.

## 未移植用例（环境与测试机制，非宿主行为）

Every `tests/*.spec.ts` case is now ported; this section lists only the cases
whose DSH assertion is a Node/Sharp mechanism that a Go package cannot express,
together with the assertion the port uses instead.

- `tests/lazy-sharp-failure.spec.ts` (1 case): pins Sharp's lazy
  native-module load failing at first use (`vi.mock` of `node:module` plus a
  `sharp()` call that never runs). Go has no native image dependency, so the
  state it describes cannot exist. Not host behaviour.
- `tests/normalization-verification.spec.ts` (1 case) and
  `tests/request-image-verification.spec.ts` (1 case): verification helpers that
  recompute Sharp output to prove the pipeline agrees with libvips. The Go
  pipeline has no libvips to agree with; the same shapes are verified by
  `verifyNormalizedImage`/`verifyRequestImage` inside every normalization and
  request-image case above.
- Byte-size goldens: DSH asserts libwebp/libjpeg byte lengths and a
  `sharp().stats()` histogram for a Sharp pipeline. `encoding_spec_test.go` and
  `normalization_spec_test.go` assert the ladder contract and header facts of
  the Go encoders' own bytes instead. The libwebp cross-check remains available
  where a native codec exists: `TestLossyWebPAgainstLibwebp` and
  `TestLosslessWebPAgainstLibwebp` compare size and PSNR against Pillow's
  libwebp and skip (environment gate, not "unported") when `python3` + Pillow
  are absent.
- Node-only observation points, each replaced by an equivalent Go assertion:
  - `vi.spyOn(encoding, 'encodeFirstWithinLimit')` (request-image "stops
    byte-limit resizing when the caller aborts an outstanding encoding") — the
    `encodeRequestCandidate` seam in `request_image.go`.
  - `vi.spyOn(attachments, 'readImage')` and
    `vi.spyOn(CompressionLimiter.prototype, 'run')` (request-image "shares one
    request transform…", "aborts the underlying request transform…", "replaces
    an aborted shared transform") — the `readImageForRequest` seam plus the
    shared-request registry (`store.inflight`), which is what the call counts
    stood for.
  - `vi.mock('node:fs/promises')` (store "syncs every object ancestor up to the
    durable boundary before returning") — the `syncDirectory` seam records the
    fsync order, and the case asserts the durable-boundary proof prefix, the
    publication tail (`objects/<aa>` then `objects`) and the durable-home
    registry.
  - `vi.mock` of `readFile` to capture the `AbortSignal` (store "forwards read
    cancellation…") — the case asserts the observable contract instead: a live
    context reads and an aborted one returns its exact cause.
  - Non-Error rejections (`CompressionLimiter` "normalizes a non-Error
    rejection…", request-image "normalizes a non-Error cancellation…"): a Go
    task returns an `error` and `context.WithCancelCause` takes an error cause,
    so the `… rejected with a non-Error value.` wrapper has no input to
    normalize. The ported cases assert that the error reaches the caller
    unchanged and the slot/transform is released.
  - `process.platform === 'win32'` guards: `TestSpecStorePublishesOnWindows`
    and the durable-directory case skip on non-Windows hosts with an
    environment reason (D13), exactly like DSH's `it.skipIf`.
- Type-level differences asserted through a different property:
  - JS can build a `readImageRequest` result object and check it has no
    `access` property; the Go struct has no such field, so the case omits that
    assertion.
  - `imageCompressionConcurrency: 0` / `requestImageMinShrinkFactor: 0`: DSH's
    schema rejects an explicit zero, and `schemastery.Parse` does too; a
    programmatic Go `Config{...: 0}` is the zero value and means "unset", which
    `index_spec_test.go` documents and tests on both paths.

## Deviations

- Test-injection seams. Three function values are declared as variables purely
  so the ported specs can observe what DSH observes with `vi.spyOn`/`vi.mock`:
  `encodeRequestCandidate` (`request_image.go`), `readImageForRequest`
  (`index.go`) and `syncDirectory` (`store.go`). They are called through the
  variable instead of the function and nothing else changes; production code
  paths are identical.
- GIF alpha. `probeGIF` reports `hasAlpha: true` for every GIF, because Sharp's
  gifload always decodes to RGBA — DSH's normalization spec pins
  `detected.hasAlpha === true` for an opaque GIF and re-encodes GIF on the WebP
  ladder. An earlier port reported alpha only for a transparent-frame GCE,
  which sent opaque GIFs down the JPEG ladder; that was a real behavioural
  divergence found while porting the spec, now fixed and covered by
  `TestSpecNormalizeReencodesGIF` / `TestSpecRasterDecodingEveryFormat`.

- Lossy WebP is written by a Go encoder (`webp_lossy.go`), not libwebp. Scope,
  all of it key frames only (RFC 6386): one token partition, no segmentation,
  no loop filter, no coefficient-probability refinement, and a skip flag for
  fully-flat macroblocks. Per macroblock it chooses between 16x16 intra
  prediction (four modes, DC/TM/VE/HE, with the 16-point Walsh-Hadamard
  transform on the block DC values) and 4x4 intra prediction (ten modes, plain
  4x4 DCT), and codes 8x8 chroma with four 4x4 DCT quadrants. Modes are picked
  by SAD, with the 4x4 path required to win by 15% to pay for its mode bits.
  The prediction functions, the reconstruction workspace, the dequantisation
  factors and the entropy contexts are transcriptions of
  `golang.org/x/image/vp8`, so the encoder's own reconstruction is bit-identical
  to the decoder's; that is what keeps intra prediction from drifting, and the
  tests assert it (decode equals reconstruction on every sample).
  - The arithmetic encoder is the decoder's exact inverse: it tracks the set of
    code values still compatible with the symbols written so far as an integer
    interval and walks the symbols backwards from a chosen code value to
    produce the stream. An earlier greedy byte emitter produced streams a
    decoder could read but interpreted differently, because a VP8 decoder pulls
    renormalisation bits in at the *bottom* of its code register.
  - Colour conversion uses libwebp's studio-range BT.601 coefficients
    (`YUV_FIX` 16) and 2x2 box chroma downsampling, so decoded colours match
    libwebp's.
  - Quantiser indices per ladder quality were measured, not guessed: the base
    index was read out of libwebp's own frame headers (Pillow 12.2.0, effort 0)
    for a photo-like gradient, a flat screenshot and uniform noise. Quality
    85/75/60 maps to 16..20 / 30..36 / 39..45, so the encoder uses the
    midpoints 18/32/41 (table `vp8QualityBaseQuant`, linear interpolation for
    other qualities). Chroma deltas `dqy1dc=dqy2dc=dqy2ac=0`, `dquvdc=-2`,
    `dquvac=+6` are the values libwebp wrote in those headers.
  - Alpha is stored the way libwebp stores it: a `VP8X` header with the alpha
    bit and an `ALPH` chunk whose payload is the VP8L encoder's stream
    (compression method 1, no filter), resynthesised by the decoder from the
    canvas size. Alpha is therefore lossless at every quality.
  - Measured against libwebp itself (same source, same quality, Pillow encode,
    both decoded by `x/image/webp` and compared in the studio colour space):

    | content | quality | Go size | libwebp size | ratio | Go PSNR |
    | --- | --- | --- | --- | --- | --- |
    | photo-like 256x192 | 85 | 6326 B | 6024 B | 1.05x | 32.74 dB |
    | photo-like 256x192 | 75 | 4904 B | 4582 B | 1.07x | 31.33 dB |
    | photo-like 256x192 | 60 | 4326 B | 4128 B | 1.05x | 30.49 dB |
    | flat screenshot 300x200 | 85 | 1058 B | 2194 B | 0.48x | 39.61 dB |
    | flat screenshot 300x200 | 75 | 928 B | 1948 B | 0.48x | 38.29 dB |
    | flat screenshot 300x200 | 60 | 872 B | 1894 B | 0.46x | 37.65 dB |
    | alpha gradient 97x53 | 85 | 422 B | 480 B | 0.88x | 37.03 dB |
    | alpha gradient 97x53 | 75 | 516 B | 456 B | 1.13x | 34.20 dB |
    | alpha gradient 97x53 | 60 | 498 B | 436 B | 1.14x | 33.01 dB |

    For reference, libwebp's PSNR on the photo-like source is 33.29 / 32.07 /
    31.48 dB at the same qualities, so the gap is 0.5-1.0 dB. The flat-content
    win is real: with no loop filter and no probability refinement the encoder
    spends no bits on filtered edges, which dominates flat UI content.
    `TestLossyWebPAgainstLibwebp` keeps the output within 1.35x of libwebp's
    size and within 2 dB of its PSNR.
  - Speed: ~6.7 megapixels/s single-threaded (0.79 MP in 131 ms, 3.15 MP in
    469 ms, a 1024x768 screenshot in 167 ms), roughly 3-6x slower than Sharp's
    `webp({effort: 0})`. The normalization pixel budget bounds the work (default
    `normalizedImageMaxPixels` is 2048x2048, so at most ~0.6 s per candidate),
    and the ladder's candidates stay lazy, so the common path encodes once. No
    lossless fallback is used for size: the lossless encoder is slower (2.9 s
    versus 1.3 s at 3.1 MP before the 4x4 search was cut down) and far larger on
    photographic content (78 KB versus 6.3 KB for 256x192), so falling back
    would be worse on both axes.
  - The one structural limit a VP8 frame has is its 19-bit first-partition
    length (the mode and skip data). A frame whose mode data would exceed it
    (roughly 26 megapixels of 4x4 modes) returns `errWebPLossyTooLarge`, and the
    ladder falls back to the lossless VP8L encoder for that candidate; the
    fallback is pinned by `TestLossyWebPFirstPartitionFallback`.
- No Sharp/libvips:
  - Metadata comes from hand-written header parsers covering PNG chunks, JPEG APPn/SOF, GIF blocks, WebP RIFF/VP8X, and EXIF orientation.
  - Decoding uses the stdlib PNG/JPEG/GIF decoders and `golang.org/x/image/webp` (lossy, lossless, ALPH). For an animated WebP the first ANMF frame is decoded and placed on the transparent canvas, as Sharp's default `pages: 1`.
- Re-encoded output:
  - Opaque images are encoded as JPEG through the stdlib encoder, using the same quality ladder (85/75/60).
  - **Alpha images are encoded as lossy WebP (VP8)** with the same ladder, which
    is what DSH does. The lossless VP8L writer in `webp_encode.go` (predictor
    transform with per-16x16-tile mode choice, subtract-green transform,
    backward-reference runs, canonical Huffman codes per channel) still produces
    the alpha plane of those files, and remains the fallback named above.
    `EncodedAlphaIsCompatible` also tolerates a codec dropping an all-opaque
    alpha channel.
  - Both bitstreams are checked three ways: round trip through the
    `golang.org/x/image/webp` decoder for every scenario (for the lossy path the
    tests also assert the decoded pixels equal the encoder's own
    reconstruction), a strict libwebp decode when `python3` + Pillow are
    installed (skipped otherwise), and size bounds on flat content (a 600x400
    screenshot: 370 bytes lossless against 6110 for PNG).
  - Resizing uses a Lanczos-3 kernel over premultiplied alpha (`golang.org/x/image/draw`), libvips' default reduce kernel, without libvips' shrink-on-load/box pre-shrink; orientation is applied manually.
  - As a result, re-encoded bytes (and their ids) differ from DSH's; for alpha
    sources the divergence is now numerical rather than structural, because both
    sides write a VP8 key frame and only the mode search, the filter and the
    entropy state differ. Pass-through images (including clean still WebP) keep
    DSH's bytes and ids. Both products still read each other's objects and cache
    entries, because all checks are header-based.
- The compression limiter is a channel semaphore, which is not strictly FIFO.
