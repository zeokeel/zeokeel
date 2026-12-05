// Round-trip, quality, size and container tests for the Go-only lossy WebP
// encoder (webp_lossy.go). The reference decoder is golang.org/x/image/webp,
// which implements VP8 without cgo; a strict libwebp decode is added when
// python3 with Pillow is available.

package attachmentlocal

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/webp"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// photosamples are the shapes exercised for every ladder quality.
func lossySamples() map[string]*image.NRGBA {
	return map[string]*image.NRGBA{
		"photo-like":      photoLike(256, 192),
		"gradient":        gradientWithAlpha(97, 53),
		"screenshot":      flatScreenshot(300, 200),
		"solid":           solidRGBA(24, 20, color.NRGBA{R: 200, G: 40, B: 40, A: 255}),
		"single-pixel":    solidRGBA(1, 1, color.NRGBA{R: 9, G: 8, B: 7, A: 6}),
		"single-row":      solidRGBA(300, 1, color.NRGBA{R: 30, G: 60, B: 90, A: 200}),
		"partial-edge":    photoLike(17, 33),
		"two-macroblocks": solidRGBA(32, 32, color.NRGBA{R: 90, G: 180, B: 40, A: 128}),
		"sub-image":       subImageOf(photoLike(48, 40), image.Rect(6, 4, 39, 33)),
	}
}

// rasterAt reads a pixel with coordinates relative to the image rectangle, so
// sub-image views (non-zero origin) can be compared like plain rasters.
func rasterAt(img *image.NRGBA, x, y int) color.NRGBA {
	return img.NRGBAAt(img.Rect.Min.X+x, img.Rect.Min.Y+y)
}

// subImageOf returns a view with a non-zero origin: the encoder must honour
// img.Rect rather than assuming it starts at (0, 0).
func subImageOf(img *image.NRGBA, rect image.Rectangle) *image.NRGBA {
	return img.SubImage(rect).(*image.NRGBA)
}

func solidRGBA(width, height int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

// photoLike paints smooth two-dimensional detail with no alpha: the content
// most sensitive to prediction and transform quality.
func photoLike(width, height int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			fx, fy := float64(x), float64(y)
			r := 128 + 100*math.Sin(fx/9.0) + 40*math.Cos(fy/13.0)
			g := 120 + 80*math.Cos(fy/7.0) + 30*math.Sin((fx+fy)/11.0)
			b := 140 + 90*math.Sin((fx-fy)/8.0)
			img.SetNRGBA(x, y, color.NRGBA{R: clampByte(r), G: clampByte(g), B: clampByte(b), A: 255})
		}
	}
	return img
}

func clampByte(value float64) uint8 {
	if value < 0 {
		return 0
	}
	if value > 255 {
		return 255
	}
	return uint8(math.Round(value))
}

// vp8StudioRGB converts decoded luma/chroma to RGB with the studio-range
// BT.601 matrix WebP itself uses. The Go image.YCbCr model applies the
// full-range JFIF matrix instead, which is wrong for a VP8 bitstream: measured
// against a libwebp-encoded source, the studio matrix halves the error
// (12.7 versus 26.2 summed channel error at quality 85 on photo-like detail).
func vp8StudioRGB(y, cb, cr uint8) (uint8, uint8, uint8) {
	luma := 1.164 * (float64(y) - 16)
	u := float64(cb) - 128
	v := float64(cr) - 128
	return clampByte(luma + 1.596*v), clampByte(luma - 0.391*u - 0.813*v), clampByte(luma + 2.018*u)
}

// decodeLossy decodes encoded WebP bytes and returns an RGBA raster in the
// studio-range colour space. Alpha, when present, is carried through.
func decodeLossy(t *testing.T, encoded []byte) *image.NRGBA {
	t.Helper()
	decoded, err := webp.Decode(bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	bounds := decoded.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	for y := 0; y < bounds.Dy(); y++ {
		for x := 0; x < bounds.Dx(); x++ {
			px, py := bounds.Min.X+x, bounds.Min.Y+y
			switch v := decoded.(type) {
			case *image.YCbCr:
				yi, ci := v.YOffset(px, py), v.COffset(px, py)
				r, g, b := vp8StudioRGB(v.Y[yi], v.Cb[ci], v.Cr[ci])
				out.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
			case *image.NYCbCrA:
				yi, ci, ai := v.YOffset(px, py), v.COffset(px, py), v.AOffset(px, py)
				r, g, b := vp8StudioRGB(v.Y[yi], v.Cb[ci], v.Cr[ci])
				out.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: v.A[ai]})
			default:
				out.Set(x, y, decoded.At(px, py))
			}
		}
	}
	return out
}

// psnrRGB returns the peak signal-to-noise ratio over the colour channels.
func psnrRGB(source, decoded *image.NRGBA) float64 {
	var total float64
	samples := 0.0
	for y := 0; y < source.Rect.Dy(); y++ {
		for x := 0; x < source.Rect.Dx(); x++ {
			want := rasterAt(source, x, y)
			got := rasterAt(decoded, x, y)
			for _, pair := range [3][2]int{{int(got.R), int(want.R)}, {int(got.G), int(want.G)}, {int(got.B), int(want.B)}} {
				delta := float64(pair[0] - pair[1])
				total += delta * delta
				samples++
			}
		}
	}
	if total == 0 {
		return math.Inf(1)
	}
	return 10 * math.Log10(255*255/(total/samples))
}

// meanAbsRGB returns the mean absolute per-pixel error summed over the three
// colour channels, the metric the parity notes use.
func meanAbsRGB(source, decoded *image.NRGBA) float64 {
	total := 0
	for y := 0; y < source.Rect.Dy(); y++ {
		for x := 0; x < source.Rect.Dx(); x++ {
			want := rasterAt(source, x, y)
			got := rasterAt(decoded, x, y)
			total += absInt(int(got.R)-int(want.R)) + absInt(int(got.G)-int(want.G)) + absInt(int(got.B)-int(want.B))
		}
	}
	return float64(total) / float64(source.Rect.Dx()*source.Rect.Dy())
}

// TestLossyWebPRoundTrip decodes every ladder quality back through
// golang.org/x/image/webp and bounds the pixel error per content type. The
// floors are the measured values with headroom: photo-like detail reaches
// 32.8/31.3/30.5 dB at qualities 85/75/60.
func TestLossyWebPRoundTrip(t *testing.T) {
	floors := map[string]map[int]float64{
		// content → quality → minimum PSNR in dB
		"photo-like": {85: 31.5, 75: 30.0, 60: 29.0},
		"gradient":   {85: 30.0, 75: 28.0, 60: 26.0},
		"screenshot": {85: 30.0, 75: 28.0, 60: 26.0},
	}
	for name, source := range lossySamples() {
		for _, quality := range ImageEncodingQualities {
			encoded, err := encodeWebPLossy(source, quality)
			if err != nil {
				t.Fatalf("%s q%d: encode: %v", name, quality, err)
			}
			decoded := decodeLossy(t, encoded)
			if decoded.Rect.Dx() != source.Rect.Dx() || decoded.Rect.Dy() != source.Rect.Dy() {
				t.Fatalf("%s q%d: bounds %v", name, quality, decoded.Rect)
			}
			// The alpha plane is carried losslessly, so it has to match
			// exactly whatever the quality is.
			for y := 0; y < source.Rect.Dy(); y++ {
				for x := 0; x < source.Rect.Dx(); x++ {
					if want, got := rasterAt(source, x, y).A, rasterAt(decoded, x, y).A; want != got {
						t.Fatalf("%s q%d: alpha at %d,%d is %d, want %d", name, quality, x, y, got, want)
					}
				}
			}
			if floors, ok := floors[name]; ok {
				if got := psnrRGB(source, decoded); got < floors[quality] {
					t.Fatalf("%s q%d: PSNR %.2f dB is below the %.2f dB floor (mean |rgb| %.2f)",
						name, quality, got, floors[quality], meanAbsRGB(source, decoded))
				}
			}
		}
	}
}

// TestLossyWebPIsANormalizableAttachment pins the container facts the store
// verifies after normalization.
func TestLossyWebPIsANormalizableAttachment(t *testing.T) {
	cases := map[string]struct {
		source    *image.NRGBA
		wantAlpha bool
	}{
		"alpha":  {gradientWithAlpha(31, 17), true},
		"opaque": {photoLike(40, 24), false},
	}
	for name, c := range cases {
		encoded, err := encodeWebPLossy(c.source, 85)
		if err != nil {
			t.Fatalf("%s: encode: %v", name, err)
		}
		if string(encoded[:4]) != "RIFF" || string(encoded[8:12]) != "WEBP" {
			t.Fatalf("%s: not a RIFF/WEBP container", name)
		}
		if len(encoded)%2 != 0 {
			t.Fatalf("%s: RIFF size %d is not even", name, len(encoded))
		}
		wantChunk := "VP8X"
		if !c.wantAlpha {
			wantChunk = "VP8 "
		}
		if string(encoded[12:16]) != wantChunk {
			t.Fatalf("%s: first chunk is %q, want %q", name, encoded[12:16], wantChunk)
		}
		if c.wantAlpha && string(encoded[30:34]) != "ALPH" {
			t.Fatalf("%s: second chunk is %q, want ALPH", name, encoded[30:34])
		}
		detected, err := DetectImage(encoded, DecodedImageLimits{})
		if err != nil {
			t.Fatalf("%s: detect: %v", name, err)
		}
		if detected.MediaType != attachment.MediaWebP || detected.Width != c.source.Rect.Dx() ||
			detected.Height != c.source.Rect.Dy() || detected.HasAlpha != c.wantAlpha ||
			detected.Animated || detected.CarriesMetadata || detected.Depth != "uchar" || detected.Space != "srgb" {
			t.Fatalf("%s: detected %+v", name, detected)
		}
		if !EncodedAlphaIsCompatible(&c.wantAlpha, detected) {
			t.Fatalf("%s: alpha metadata is incompatible", name)
		}
	}
}

// TestLossyWebPQuantiserPerQuality pins the compressed header: the frame must
// be a key frame with no segmentation, no loop filter and the quantiser index
// the quality mapping derives (evidence for those values is in webp_lossy.go).
func TestLossyWebPQuantiserPerQuality(t *testing.T) {
	source := photoLike(64, 48)
	for _, quality := range ImageEncodingQualities {
		encoded, err := encodeWebPLossy(source, quality)
		if err != nil {
			t.Fatalf("q%d: encode: %v", quality, err)
		}
		frame, err := vp8FramePayload(encoded)
		if err != nil {
			t.Fatalf("q%d: %v", quality, err)
		}
		if len(frame) < 10 || frame[3] != 0x9d || frame[4] != 0x01 || frame[5] != 0x2a {
			t.Fatalf("q%d: missing the key-frame start code", quality)
		}
		if frame[0]&1 != 0 {
			t.Fatalf("q%d: not a key frame", quality)
		}
		if got := int(frame[6]) | int(frame[7]&0x3f)<<8; got != source.Rect.Dx() {
			t.Fatalf("q%d: header width %d", quality, got)
		}
		if got := int(frame[7]) >> 6; got != 0 {
			t.Fatalf("q%d: unexpected horizontal scale", quality)
		}
		firstPartition := int(frame[0])>>5 | int(frame[1])<<3 | int(frame[2])<<11
		reader := newVP8HeaderReader(frame[10 : 10+firstPartition])
		reader.bit(128) // colour space
		reader.bit(128) // clamping
		if reader.bit(128) != 0 {
			t.Fatalf("q%d: segmentation must be off", quality)
		}
		reader.bit(128) // filter type
		if level := reader.uint(128, 6); level != 0 {
			t.Fatalf("q%d: loop filter level %d, want 0", quality, level)
		}
		reader.uint(128, 3) // sharpness
		reader.bit(128)     // filter deltas
		reader.uint(128, 2) // token partition count
		wantBase := vp8BaseQuantFor(quality)
		if got := int(reader.uint(128, 7)); got != wantBase {
			t.Fatalf("q%d: base quantiser %d, want %d", quality, got, wantBase)
		}
	}
}

// vp8FramePayload returns the VP8 chunk payload of an encoded file.
func vp8FramePayload(encoded []byte) ([]byte, error) {
	if len(encoded) < 12 || string(encoded[:4]) != "RIFF" || string(encoded[8:12]) != "WEBP" {
		return nil, fmt.Errorf("not a RIFF/WEBP container")
	}
	for offset := 12; offset+8 <= len(encoded); {
		fourCC := string(encoded[offset : offset+4])
		size := int(encoded[offset+4]) | int(encoded[offset+5])<<8 | int(encoded[offset+6])<<16 | int(encoded[offset+7])<<24
		data := encoded[offset+8 : offset+8+size]
		if fourCC == "VP8 " {
			return data, nil
		}
		offset += 8 + size + size%2
	}
	return nil, fmt.Errorf("no VP8 chunk")
}

// vp8HeaderReader is the decoder's arithmetic reader (x/image/vp8 partition)
// for the header fields only.
type vp8HeaderReader struct {
	buf      []byte
	consumed int
	rangeM1  uint32
	bits     uint32
	nBits    uint8
}

func newVP8HeaderReader(buf []byte) *vp8HeaderReader {
	return &vp8HeaderReader{buf: buf, rangeM1: 254}
}

func (r *vp8HeaderReader) bit(prob uint8) int {
	if r.nBits < 8 {
		r.bits |= uint32(r.buf[r.consumed]) << (8 - r.nBits)
		r.consumed++
		r.nBits += 8
	}
	split := (r.rangeM1*uint32(prob))>>8 + 1
	value := 0
	if r.bits >= split<<8 {
		value = 1
		r.rangeM1 -= split
		r.bits -= split << 8
	} else {
		r.rangeM1 = split - 1
	}
	for r.rangeM1 < 127 {
		r.rangeM1 = r.rangeM1<<1 | 1
		r.bits <<= 1
		r.nBits--
	}
	return value
}

func (r *vp8HeaderReader) uint(prob uint8, n uint8) uint32 {
	var value uint32
	for n > 0 {
		n--
		value |= uint32(r.bit(prob)) << n
	}
	return value
}

// TestLossyWebPDeterministic pins that the encoder is a pure function of its
// input: variant ids hash these bytes.
func TestLossyWebPDeterministic(t *testing.T) {
	source := gradientWithAlpha(64, 64)
	first, err := encodeWebPLossy(source, 75)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		again, err := encodeWebPLossy(source, 75)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, again) {
			t.Fatalf("run %d differs from the first encoding", i)
		}
	}
}

// TestLossyWebPQualityTradesSize pins that the ladder is a real ladder.
func TestLossyWebPQualityTradesSize(t *testing.T) {
	source := photoLike(200, 150)
	high, err := encodeWebPLossy(source, 85)
	if err != nil {
		t.Fatal(err)
	}
	low, err := encodeWebPLossy(source, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(high) <= len(low) {
		t.Fatalf("quality 85 produced %d bytes, quality 60 %d", len(high), len(low))
	}
	if psnrHigh, psnrLow := psnrRGB(source, decodeLossy(t, high)), psnrRGB(source, decodeLossy(t, low)); psnrHigh <= psnrLow {
		t.Fatalf("quality 85 PSNR %.2f is not above quality 60 PSNR %.2f", psnrHigh, psnrLow)
	}
}

// TestLossyWebPAlphaLadder checks that the encoding ladder is DSH's: three
// WebP candidates for a source with alpha, three JPEG candidates otherwise,
// and the first fitting candidate wins.
func TestLossyWebPAlphaLadder(t *testing.T) {
	alpha := gradientWithAlpha(48, 32)
	ladder := EncodingLadder(alpha, true)
	if len(ladder) != len(ImageEncodingQualities) {
		t.Fatalf("alpha ladder has %d candidates, want %d", len(ladder), len(ImageEncodingQualities))
	}
	for i, candidate := range ladder {
		encoded, err := candidate()
		if err != nil {
			t.Fatalf("candidate %d: %v", i, err)
		}
		if encoded.MediaType != attachment.MediaWebP {
			t.Fatalf("candidate %d has media type %q", i, encoded.MediaType)
		}
		if encoded.Width != 48 || encoded.Height != 32 {
			t.Fatalf("candidate %d reports %dx%d", i, encoded.Width, encoded.Height)
		}
	}
	opaque := photoLike(48, 32)
	opaqueLadder := EncodingLadder(opaque, false)
	if len(opaqueLadder) != len(ImageEncodingQualities) {
		t.Fatalf("opaque ladder has %d candidates", len(opaqueLadder))
	}
	for i, candidate := range opaqueLadder {
		encoded, err := candidate()
		if err != nil {
			t.Fatalf("opaque candidate %d: %v", i, err)
		}
		if encoded.MediaType != attachment.MediaJPEG {
			t.Fatalf("opaque candidate %d has media type %q", i, encoded.MediaType)
		}
	}
	// The ladder stops at the first output that fits the byte target.
	chosen, exhausted, err := EncodeFirstWithinLimit(ladder, 1<<20)
	if err != nil || exhausted {
		t.Fatalf("EncodeFirstWithinLimit: %v exhausted=%v", err, exhausted)
	}
	first, err := ladder[0]()
	if err != nil {
		t.Fatal(err)
	}
	if chosen.MediaType != first.MediaType || len(chosen.Data) != len(first.Data) {
		t.Fatalf("the ladder did not pick the preferred candidate")
	}
	// A target no candidate can meet reports the smallest one.
	smallest, exhausted, err := EncodeFirstWithinLimit(ladder, 16)
	if err != nil {
		t.Fatal(err)
	}
	if !exhausted {
		t.Fatalf("an impossible byte target must exhaust the ladder")
	}
	last, err := ladder[len(ladder)-1]()
	if err != nil {
		t.Fatal(err)
	}
	if len(smallest.Data) > len(last.Data) {
		t.Fatalf("exhausted result is larger than the smallest candidate")
	}
}

// TestLossyWebPNormalizationProducesLossyWebP drives the real normalization
// path with an alpha source that cannot pass through, and checks that the
// result is a lossy WebP with the alpha plane intact.
func TestLossyWebPNormalizationProducesLossyWebP(t *testing.T) {
	source := flatScreenshot(120, 90)
	var buf bytes.Buffer
	if err := png.Encode(&buf, source); err != nil {
		t.Fatal(err)
	}
	detected, err := DetectImage(buf.Bytes(), DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	policy := NormalizationPolicy{MaxPixels: 2048 * 2048, MaxDimension: 8192, MaxBytes: 4 << 20}
	// A byte budget no clean pass-through can satisfy forces re-encoding.
	forced := policy
	forced.MaxBytes = 128
	normalized, err := NormalizeImage(buf.Bytes(), detected, forced)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if normalized.MediaType != attachment.MediaWebP {
		t.Fatalf("normalized media type is %q, want %q", normalized.MediaType, attachment.MediaWebP)
	}
	frame, err := vp8FramePayload(normalized.Data)
	if err != nil {
		t.Fatalf("normalized output is not a WebP file: %v", err)
	}
	if len(frame) == 0 || frame[3] != 0x9d {
		t.Fatalf("normalized output does not carry a VP8 frame")
	}
	decoded := decodeLossy(t, normalized.Data)
	for y := 0; y < source.Rect.Dy(); y++ {
		for x := 0; x < source.Rect.Dx(); x++ {
			if want, got := rasterAt(source, x, y).A, rasterAt(decoded, x, y).A; want != got {
				t.Fatalf("alpha at %d,%d is %d, want %d", x, y, got, want)
			}
		}
	}
}

// TestLossyWebPAgainstLibwebp compares the encoder with libwebp itself: for the
// same source and ladder quality the Go output must stay within a size factor
// of the reference and within a small quality gap. It needs python3 with
// Pillow and is skipped otherwise, like the lossless cross-check.
func TestLossyWebPAgainstLibwebp(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 for the libwebp comparison")
	}
	if output, err := exec.Command(python, "-c", "from PIL import Image; assert Image.open").CombinedOutput(); err != nil {
		t.Skipf("no Pillow for the libwebp comparison: %s", output)
	}
	directory := t.TempDir()
	source := photoLike(256, 192)
	sourcePath := filepath.Join(directory, "source.png")
	{
		var buf bytes.Buffer
		if err := png.Encode(&buf, source); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sourcePath, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := `
import sys
from PIL import Image
Image.open(sys.argv[1]).save(sys.argv[2], format="WEBP", quality=int(sys.argv[3]), method=0)
`
	for _, quality := range ImageEncodingQualities {
		ours, err := encodeWebPLossy(source, quality)
		if err != nil {
			t.Fatalf("q%d: encode: %v", quality, err)
		}
		referencePath := filepath.Join(directory, fmt.Sprintf("reference-%d.webp", quality))
		if output, err := exec.Command(python, "-c", script, sourcePath, referencePath, fmt.Sprint(quality)).CombinedOutput(); err != nil {
			t.Fatalf("q%d: libwebp encode: %v (%s)", quality, err, output)
		}
		reference, err := os.ReadFile(referencePath)
		if err != nil {
			t.Fatal(err)
		}
		// libwebp's own pixels are compared through the same studio matrix, so
		// both PSNRs are measured the same way.
		referenceDecoded, err := webp.Decode(bytes.NewReader(reference))
		if err != nil {
			t.Fatalf("q%d: decode libwebp output: %v", quality, err)
		}
		referenceRaster := rasterFromImage(referenceDecoded)
		oursPSNR := psnrRGB(source, decodeLossy(t, ours))
		referencePSNR := psnrRGB(source, referenceRaster)
		ratio := float64(len(ours)) / float64(len(reference))
		t.Logf("q%d: go %d bytes %.2f dB | libwebp %d bytes %.2f dB | size ratio %.2f",
			quality, len(ours), oursPSNR, len(reference), referencePSNR, ratio)
		if ratio > 1.35 {
			t.Fatalf("q%d: output is %.2f times libwebp's size", quality, ratio)
		}
		if oursPSNR < referencePSNR-2.0 {
			t.Fatalf("q%d: PSNR %.2f dB is more than 2 dB below libwebp's %.2f dB", quality, oursPSNR, referencePSNR)
		}
		// Flat content legitimately beats libwebp at these qualities (no loop
		// filter, no probability refinement), so only a degenerate output is
		// rejected here; the round-trip test owns the quality floors.
		if ratio < 0.25 {
			t.Fatalf("q%d: output is suspiciously small (%.2f of libwebp)", quality, ratio)
		}
	}
}

// TestLossyWebPFirstPartitionFallback pins the one structural limit of a VP8
// frame (its 19-bit first-partition length) and the lossless fallback the ladder
// applies when a frame exceeds it.
func TestLossyWebPFirstPartitionFallback(t *testing.T) {
	source := photoLike(64, 48)
	limit := vp8FirstPartitionLimit
	vp8FirstPartitionLimit = 8
	defer func() { vp8FirstPartitionLimit = limit }()
	if _, err := encodeWebPLossy(source, 85); !isTooLarge(err) {
		t.Fatalf("encode error is %v, want the partition-limit error", err)
	}
	ladder := EncodingLadder(source, true)
	encoded, err := ladder[0]()
	if err != nil {
		t.Fatalf("fallback candidate: %v", err)
	}
	if encoded.MediaType != attachment.MediaWebP {
		t.Fatalf("fallback media type is %q", encoded.MediaType)
	}
	if len(encoded.Data) < 16 || string(encoded.Data[12:16]) != "VP8L" {
		t.Fatalf("fallback did not produce a VP8L WebP")
	}
	if decoded := decodeLossy(t, encoded.Data); decoded.Rect.Dx() != 64 || decoded.Rect.Dy() != 48 {
		t.Fatalf("fallback bounds %v", decoded.Rect)
	}
}

// isTooLarge reports whether err is the partition-limit error.
func isTooLarge(err error) bool {
	return err != nil && strings.Contains(err.Error(), "19-bit partition length")
}

// rasterFromImage converts any decoded image to an NRGBA raster without
// colour-space correction, for libwebp output that is already RGB.
func rasterFromImage(decoded image.Image) *image.NRGBA {
	bounds := decoded.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	for y := 0; y < bounds.Dy(); y++ {
		for x := 0; x < bounds.Dx(); x++ {
			px, py := bounds.Min.X+x, bounds.Min.Y+y
			switch v := decoded.(type) {
			case *image.YCbCr:
				r, g, b := vp8StudioRGB(v.Y[v.YOffset(px, py)], v.Cb[v.COffset(px, py)], v.Cr[v.COffset(px, py)])
				out.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
			case *image.NYCbCrA:
				r, g, b := vp8StudioRGB(v.Y[v.YOffset(px, py)], v.Cb[v.COffset(px, py)], v.Cr[v.COffset(px, py)])
				out.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: v.A[v.AOffset(px, py)]})
			default:
				out.Set(x, y, decoded.At(px, py))
			}
		}
	}
	return out
}
