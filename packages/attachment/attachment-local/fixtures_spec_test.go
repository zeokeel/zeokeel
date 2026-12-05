// Sharp-free fixture set for the ported DSH attachment-local specs.
//
// DSH's `tests/*.spec.ts` build their inputs with Sharp/libvips. Nothing here
// calls out to a native encoder: every fixture is produced deterministically by
// this package's own Go codecs (webp_lossy.go, webp_encode.go), the standard
// library PNG/JPEG/GIF encoders, or a hand-written container writer for the
// shapes the standard library cannot emit (3-channel 16-bit PNG, CMYK-marked
// JPEG). Fixed seeds and fixed painters mean two runs produce identical bytes
// on every platform, so the specs assert structure and content, never a
// libvips pixel golden.
//
// Container choices mirror what Sharp writes for the same input, because the
// detector reads containers, not pixels: an opaque 4-channel source keeps its
// alpha band (`image.RGBA` -> PNG colour type 6), a 3-channel source does not
// (`image.NRGBA` fully opaque -> PNG colour type 2), and 16-bit rasters use
// colour type 2/6 at bit depth 16.

package attachmentlocal

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

// specSpecState is DSH's xorshift32 generator (`noisePixels` in
// tests/normalization.spec.ts, `complexAlphaImage` in
// tests/request-image.spec.ts): the same seed yields the same byte sequence
// here as in the TypeScript fixtures.
type specRand struct{ state uint32 }

func newSpecRand(seed uint32) *specRand { return &specRand{state: seed} }

func (r *specRand) next() uint8 {
	r.state ^= r.state << 13
	r.state ^= r.state >> 17
	r.state ^= r.state << 5
	return uint8(r.state & 0xff)
}

// specNoiseRGB is DSH's `noisePixels(width, height)`.
func specNoiseRGB(width, height int, seed uint32) []uint8 {
	pixels := make([]uint8, width*height*3)
	random := newSpecRand(seed)
	for i := range pixels {
		pixels[i] = random.next()
	}
	return pixels
}

// specComplexAlpha is DSH's `complexAlphaImage(width, height, opaque)`: RGBA
// noise, with alpha pinned to 255 when opaque.
func specComplexAlpha(width, height int, opaque bool, seed uint32) []uint8 {
	pixels := make([]uint8, width*height*4)
	random := newSpecRand(seed)
	for offset := 0; offset < len(pixels); offset += 4 {
		channels := 4
		if opaque {
			channels = 3
		}
		for channel := 0; channel < channels; channel++ {
			pixels[offset+channel] = random.next()
		}
		if opaque {
			pixels[offset+3] = 0xff
		}
	}
	return pixels
}

// specRawRows packs 8-bit rows into raw pixel data (alpha or not).
func specNRGBA(width, height int, pixels []uint8) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	copy(img.Pix, pixels)
	return img
}

// specEncodePNG encodes any image with the standard library encoder.
func specEncodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

// specRGBPNG encodes 3-channel raw pixels as an RGB PNG (colour type 2),
// which is what Sharp writes for a `channels: 3` input.
func specRGBPNG(t *testing.T, width, height int, pixels []uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for i, value := range pixels {
		img.Pix[i/3*4+i%3] = value
	}
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 0xff
	}
	return specEncodePNG(t, img)
}

// specRGBAPNG encodes 4-channel raw pixels, keeping the alpha band.
func specRGBAPNG(t *testing.T, width, height int, pixels []uint8) []byte {
	t.Helper()
	return specEncodePNG(t, specNRGBA(width, height, pixels))
}

// specNoisePNG is DSH's `noiseImage(w, h, 'png')`: an RGB-noise PNG.
func specNoisePNG(t *testing.T, width, height int, seed uint32) []byte {
	t.Helper()
	img := specNRGBA(width, height, specNoiseRGB(width, height, seed))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 0xff
	}
	return specEncodePNG(t, img)
}

// specOpaqueAlphaPNG writes an 8-bit PNG that keeps an all-opaque alpha band
// (colour type 6), which is what libvips writes for Sharp's 4-channel input.
// Go's PNG encoder would collapse it to colour type 2, so the container is
// written by hand; the detector under test then reports `hasAlpha: true`
// exactly as it does for the Sharp-built fixture.
func specOpaqueAlphaPNG(width, height int, pixels []uint8) []byte {
	return specRawPNG(width, height, 6, 8, pixels)
}

// specNoiseJPEG is DSH's `noiseImage(w, h, 'jpeg')` (Sharp's default quality).
func specNoiseJPEG(t *testing.T, width, height int, seed uint32) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, specNRGBA(width, height, specNoiseRGB(width, height, seed)), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

// specFlatRGBA is DSH's `flatImage` background {12, 200, 64, alpha}: straight
// (non-premultiplied) samples, as Sharp's `background` object specifies them.
func specFlatRGBA(width, height int, alpha bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2] = 12, 200, 64
		img.Pix[i+3] = 0xff
		if alpha {
			img.Pix[i+3] = 128
		}
	}
	return img
}

// specFlatPNG is DSH's `flatImage(w, h, 'png', alpha)`.
func specFlatPNG(t *testing.T, width, height int, alpha bool) []byte {
	t.Helper()
	return specEncodePNG(t, specFlatRGBA(width, height, alpha))
}

// specComplexAlphaPNG is DSH's `complexAlphaImage(w, h, opaque)`: RGBA noise
// whose alpha band is kept even when every sample is opaque (Sharp keeps the
// fourth channel; `removeAlpha()` is the 3-channel variant).
func specComplexAlphaPNG(t *testing.T, width, height int, opaque bool) []byte {
	t.Helper()
	pixels := specComplexAlpha(width, height, opaque, 0x2545f491)
	if opaque {
		return specOpaqueAlphaPNG(width, height, pixels)
	}
	return specEncodePNG(t, specNRGBA(width, height, pixels))
}

// specFlatWebP is DSH's `flatImage(w, h, 'webp', alpha)`: lossless WebP when
// the source carries alpha, the default (lossy) WebP otherwise.
func specFlatWebP(t *testing.T, width, height int, alpha bool) []byte {
	t.Helper()
	var (
		data []byte
		err  error
	)
	if alpha {
		data, err = encodeWebPLossless(specFlatRGBA(width, height, true))
	} else {
		data, err = encodeWebPLossy(specFlatRGBA(width, height, false), ImageEncodingQualities[0])
	}
	if err != nil {
		t.Fatalf("encode WebP: %v", err)
	}
	return data
}

// specFlatGIF is DSH's `flatImage(w, h, 'gif')`.
func specFlatGIF(t *testing.T, width, height int) []byte {
	t.Helper()
	palette := color.Palette{color.RGBA{12, 200, 64, 255}, color.RGBA{0, 0, 0, 255}}
	img := image.NewPaletted(image.Rect(0, 0, width, height), palette)
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatalf("gif.Encode: %v", err)
	}
	return buf.Bytes()
}

// specGradientPNG is the `side x side` opaque gradient DSH paints in
// tests/normalization.spec.ts (x, y, (x+y)>>1).
func specGradientPNG(t *testing.T, side int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), uint8((x + y) >> 1), 0xff})
		}
	}
	return specEncodePNG(t, img)
}

// --- hand-written PNG containers ---------------------------------------

// specPNGChunk renders one PNG chunk (length, type, body, CRC).
func specPNGChunk(kind string, body []byte) []byte {
	chunk := make([]byte, 0, len(body)+12)
	chunk = binary.BigEndian.AppendUint32(chunk, uint32(len(body)))
	chunk = append(chunk, kind...)
	chunk = append(chunk, body...)
	return binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
}

// specInsertPNGChunk inserts a chunk directly after IHDR, which is where Sharp
// writes iCCP and where tEXt/eXIf may legally appear.
func specInsertPNGChunk(data []byte, kind string, body []byte) []byte {
	out := append([]byte{}, data[:33]...)
	out = append(out, specPNGChunk(kind, body)...)
	return append(out, data[33:]...)
}

// specRawPNG builds a PNG with an explicit colour type and bit depth. The
// standard library encoder only emits 16-bit RGBA, so the 16-bit RGB source
// DSH gets from `toColourspace('rgb16')` (colour type 2, bit depth 16) is
// written here by hand: IHDR, one IDAT of filter-0 scanlines, IEND.
func specRawPNG(width, height, colorType, bitDepth int, samples []uint8) []byte {
	channels := 3
	if colorType == 6 {
		channels = 4
	}
	stride := width * channels * bitDepth / 8
	raw := make([]byte, 0, height*(stride+1))
	for y := 0; y < height; y++ {
		raw = append(raw, 0) // filter: none
		raw = append(raw, samples[y*stride:(y+1)*stride]...)
	}
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(raw); err != nil {
		panic(err)
	}
	if err := writer.Close(); err != nil {
		panic(err)
	}
	ihdr := make([]byte, 0, 13)
	ihdr = binary.BigEndian.AppendUint32(ihdr, uint32(width))
	ihdr = binary.BigEndian.AppendUint32(ihdr, uint32(height))
	ihdr = append(ihdr, uint8(bitDepth), uint8(colorType), 0, 0, 0)
	out := []byte("\x89PNG\r\n\x1a\n")
	out = append(out, specPNGChunk("IHDR", ihdr)...)
	out = append(out, specPNGChunk("IDAT", compressed.Bytes())...)
	return append(out, specPNGChunk("IEND", nil)...)
}

// spec16BitPNG is DSH's `toColourspace('rgb16').png()` source: a 16-bit
// raster whose detector facts are depth `ushort` and space `rgb16`, with alpha
// only for the 4-channel variant.
func spec16BitPNG(width, height int, alpha bool) []byte {
	channels := 3
	colorType := 2
	if alpha {
		channels = 4
		colorType = 6
	}
	samples := make([]uint8, width*height*channels*2)
	random := newSpecRand(0x2545f491)
	for i := 0; i < len(samples); i += 2 {
		value := uint16(random.next())<<8 | uint16(random.next())
		samples[i], samples[i+1] = uint8(value>>8), uint8(value)
	}
	return specRawPNG(width, height, colorType, 16, samples)
}

// specICCPNG is DSH's `.png().withIccProfile('p3')`: an IDAT-only PNG plus an
// iCCP chunk holding a zlib-compressed profile. The bytes are a stand-in for
// the P3 profile (the detector reads the chunk name, not the profile), which
// keeps the fixture small and licence-free.
func specICCPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var profile bytes.Buffer
	writer := zlib.NewWriter(&profile)
	if _, err := writer.Write([]byte("spec-sharp-free-display-p3")); err != nil {
		t.Fatalf("zlib: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("zlib: %v", err)
	}
	body := append([]byte("ICC profile\x00"), 0)
	body = append(body, profile.Bytes()...)
	return specInsertPNGChunk(specFlatPNG(t, width, height, false), "iCCP", body)
}

// --- hand-written JPEG containers --------------------------------------

// specInsertJPEGSegment splices one marker segment in right after SOI.
func specInsertJPEGSegment(data []byte, marker byte, body []byte) []byte {
	segment := []byte{0xFF, marker, byte((len(body) + 2) >> 8), byte(len(body) + 2)}
	segment = append(segment, body...)
	out := append([]byte{}, data[:2]...)
	out = append(out, segment...)
	return append(out, data[2:]...)
}

// specExifOrientation is a minimal big-endian TIFF block carrying only tag
// 0x0112, as Sharp writes for `.withMetadata({ orientation })`.
func specExifOrientation(orientation byte) []byte {
	// Header (Exif\0\0), big-endian TIFF header, IFD0 with a single entry
	// (tag 0x0112, type SHORT, count 1, value = orientation), next IFD 0.
	exif := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01")
	exif = append(exif, 0, orientation, 0, 0, 0, 0)
	return exif
}

// specOrientedJPEG is DSH's `jpeg().withMetadata({ orientation })`: a real
// 4x2 baseline JPEG with an EXIF APP1 segment carrying the orientation.
func specOrientedJPEG(t *testing.T, orientation byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, specFlatRGBA(4, 2, false), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return specInsertJPEGSegment(buf.Bytes(), 0xE1, specExifOrientation(orientation))
}

// specCMYKJPEG is DSH's `toColourspace('cmyk').jpeg()` source: a baseline JPEG
// whose frame header declares four components. Go's JPEG encoder writes one or
// three components only, so the header is assembled here; the cache verifier
// under test reads exactly this header (four components -> space `cmyk`).
func specCMYKJPEG() []byte {
	out := []byte{0xFF, 0xD8} // SOI
	app14 := []byte("Adobe\x00\x64\x00\x00\x00\x00\x00")
	out = append(out, specMarkerSegment(0xEE, app14)...)
	sof := []byte{
		8,    // sample precision
		0, 8, // height 8
		0, 8, // width 8
		4, // four components
	}
	for component := 1; component <= 4; component++ {
		sof = append(sof, byte(component), 0x11, 0) // id, 1x1 sampling, quant table 0
	}
	out = append(out, specMarkerSegment(0xC0, sof)...)
	sos := []byte{4}
	for component := 1; component <= 4; component++ {
		sos = append(sos, byte(component), 0x00)
	}
	sos = append(sos, 0, 63, 0)
	out = append(out, specMarkerSegment(0xDA, sos)...)
	out = append(out, 0x00, 0x3F, 0x00) // placeholder entropy segment
	return append(out, 0xFF, 0xD9)
}

func specMarkerSegment(marker byte, body []byte) []byte {
	segment := []byte{0xFF, marker, byte((len(body) + 2) >> 8), byte(len(body) + 2)}
	return append(segment, body...)
}

// specTwoFrameGIF is the two-frame 1x1 GIF DSH assembles in
// tests/image.spec.ts, byte for byte.
func specTwoFrameGIF() []byte {
	header := mustHex("47494638396101000100800000000000ffffff")
	frame := mustHex("21f90401000000002c0000000001000100000202440100")
	out := append([]byte{}, header...)
	out = append(out, frame...)
	out = append(out, frame...)
	return append(out, 0x3b)
}

func mustHex(value string) []byte {
	out := make([]byte, len(value)/2)
	for i := 0; i < len(out); i++ {
		out[i] = specHexDigit(value[2*i])<<4 | specHexDigit(value[2*i+1])
	}
	return out
}

func specHexDigit(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	}
	return c - 'A' + 10
}

// --- synthetic screenshot ----------------------------------------------

type specRect struct{ x0, y0, x1, y1 float64 }

// specTextScreenshotPNG stands in for DSH's rendered SVG text screenshot
// (`<text font-size="170" fill="#112f4d">Readable text</text>`): dark
// seven-segment glyphs on white, anti-aliased with 4x4 coverage sampling.
// Sharp would rasterise the SVG with FreeType; the assertion under test is
// that downscaling and JPEG encoding keep the glyph cores dark and the paper
// white, so the painter only needs that contrast range.
func specTextScreenshotPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	const stroke = 26.0
	ink := [3]float64{0x11, 0x2f, 0x4d}
	rects := []specRect{}
	addGlyph := func(x0, y0 float64, segments string) {
		w, h, half, t := 110.0, 170.0, 85.0, stroke
		for _, segment := range segments {
			switch segment {
			case 't':
				rects = append(rects, specRect{x0, y0, x0 + w, y0 + t})
			case 'm':
				rects = append(rects, specRect{x0, y0 + half - t/2, x0 + w, y0 + half + t/2})
			case 'b':
				rects = append(rects, specRect{x0, y0 + h - t, x0 + w, y0 + h})
			case 'l':
				rects = append(rects, specRect{x0, y0, x0 + t, y0 + half})
			case 'r':
				rects = append(rects, specRect{x0 + w - t, y0, x0 + w, y0 + half})
			case 'L':
				rects = append(rects, specRect{x0, y0 + half, x0 + t, y0 + h})
			case 'R':
				rects = append(rects, specRect{x0 + w - t, y0 + half, x0 + w, y0 + h})
			}
		}
	}
	// "E", "A", "H": enough strokes to pin both the dark core and the gaps.
	addGlyph(48, 120, "tmblL")
	addGlyph(228, 120, "trlmLR")
	addGlyph(408, 120, "lrLm")   // H: both uprights plus the crossbar
	addGlyph(588, 120, "tmblR")  // "e"-like
	addGlyph(768, 120, "trmblL") // "G"-like

	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	const samples = 4
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			inside := 0
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					px := float64(x) + (float64(sx)+0.5)/samples
					py := float64(y) + (float64(sy)+0.5)/samples
					for _, r := range rects {
						if px >= r.x0 && px < r.x1 && py >= r.y0 && py < r.y1 {
							inside++
							break
						}
					}
				}
			}
			c := float64(inside) / (samples * samples)
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(255 + (ink[0]-255)*c),
				G: uint8(255 + (ink[1]-255)*c),
				B: uint8(255 + (ink[2]-255)*c),
				A: 0xff,
			})
		}
	}
	return specEncodePNG(t, img)
}
