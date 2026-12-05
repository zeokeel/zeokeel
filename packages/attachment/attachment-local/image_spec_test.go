// Port of DSH packages/attachment/attachment-local/tests/image.spec.ts.
//
// DSH builds its fixtures with Sharp (`sharp({create:{...}}).toFormat(...)`)
// and reads facts back through libvips. Here the inputs come from the
// Sharp-free fixture set in fixtures_spec_test.go, and every assertion is a
// container-header fact (format, dimensions, frame count, retained metadata,
// depth, colour space, alpha) rather than a libvips pixel golden, so the cases
// are reproducible without a native encoder.

package attachmentlocal

import (
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// TestSpecRasterDecodingEveryFormat is image.spec.ts "decodes every supported
// format and its intrinsic dimensions".
func TestSpecRasterDecodingEveryFormat(t *testing.T) {
	cases := []struct {
		format    string
		mediaType attachment.ImageMediaType
		data      []byte
	}{
		{"png", attachment.MediaPNG, specFlatPNG(t, 3, 2, false)},
		{"jpeg", attachment.MediaJPEG, specNoiseJPEG(t, 3, 2, 0x2545f491)},
		{"webp", attachment.MediaWebP, specFlatWebP(t, 3, 2, false)},
		{"gif", attachment.MediaGIF, specFlatGIF(t, 3, 2)},
	}
	for _, test := range cases {
		d, err := DetectImage(test.data, DecodedImageLimits{})
		if err != nil {
			t.Fatalf("%s: %v", test.format, err)
		}
		if d.MediaType != test.mediaType || d.Width != 3 || d.Height != 2 || d.Animated ||
			d.CarriesMetadata || d.Depth != "uchar" || d.Space != "srgb" {
			t.Fatalf("%s: %+v", test.format, d)
		}
	}
}

// TestSpecDetectRejectsExcessDecodedPixels is image.spec.ts "rejects excess
// decoded pixels before decoding".
func TestSpecDetectRejectsExcessDecodedPixels(t *testing.T) {
	_, err := DetectImage(specFlatPNG(t, 3, 2, false), DecodedImageLimits{MaxPixels: 5})
	if attachment.CodeOf(err) != "IMAGE_TOO_MANY_PIXELS" {
		t.Fatalf("code %q (%v)", attachment.CodeOf(err), err)
	}
}

// TestSpecDetectPerSideLimitBoundary is image.spec.ts "rejects a side above the
// per-side limit and accepts a side exactly at it".
func TestSpecDetectPerSideLimitBoundary(t *testing.T) {
	data := specFlatPNG(t, 3, 2, false)
	if _, err := DetectImage(data, DecodedImageLimits{MaxDimension: 2}); attachment.CodeOf(err) != "IMAGE_DIMENSION_TOO_LARGE" {
		t.Fatalf("limit 2: code %q (%v)", attachment.CodeOf(err), err)
	}
	d, err := DetectImage(data, DecodedImageLimits{MaxDimension: 3})
	if err != nil {
		t.Fatal(err)
	}
	if d.MediaType != attachment.MediaPNG || d.Width != 3 || d.Height != 2 || d.Animated ||
		d.CarriesMetadata || d.Depth != "uchar" || d.Space != "srgb" {
		t.Fatalf("%+v", d)
	}
}

// TestSpecDetectMalformedAndTruncated is image.spec.ts "rejects malformed bytes
// and truncated payloads with readable headers". DSH proves the header is
// still readable by asking libvips for the truncated file's metadata; here the
// header parser returns its partial facts alongside the truncation error (the
// public DetectImage/ProbeImage entry points reject, as DSH's do).
func TestSpecDetectMalformedAndTruncated(t *testing.T) {
	if _, err := DetectImage([]byte{1, 2, 3}, DecodedImageLimits{}); attachment.CodeOf(err) != "INVALID_IMAGE" {
		t.Fatalf("malformed: code %q (%v)", attachment.CodeOf(err), err)
	}
	// TIFF: a format Sharp accepts and this package does not.
	tiff := []byte("II\x2a\x00\x08\x00\x00\x00\x00\x00")
	if _, err := DetectImage(tiff, DecodedImageLimits{}); attachment.CodeOf(err) != "INVALID_IMAGE" {
		t.Fatalf("tiff: code %q (%v)", attachment.CodeOf(err), err)
	}
	complete := specFlatPNG(t, 3, 2, false)
	truncated := complete[:62]
	d, err := probeHeader(truncated)
	if err == nil {
		t.Fatal("truncated header should report the truncation")
	}
	if d.Width != 3 || d.Height != 2 {
		t.Fatalf("partial header %+v", d)
	}
	if _, err := DetectImage(truncated, DecodedImageLimits{}); attachment.CodeOf(err) != "INVALID_IMAGE" {
		t.Fatalf("truncated: code %q (%v)", attachment.CodeOf(err), err)
	}
}

// TestSpecDetectAnimationAndOrientationAxes is image.spec.ts "reports animation
// from a multi-frame container and perceived axes from EXIF orientation".
func TestSpecDetectAnimationAndOrientationAxes(t *testing.T) {
	d, err := DetectImage(specTwoFrameGIF(), DecodedImageLimits{})
	if err != nil || d.MediaType != attachment.MediaGIF || !d.Animated {
		t.Fatalf("two-frame GIF %+v %v", d, err)
	}

	// Orientation 6 rotates 90 degrees: the perceived source is 2x4.
	d, err = DetectImage(specOrientedJPEG(t, 6), DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if d.MediaType != attachment.MediaJPEG || d.Width != 2 || d.Height != 4 || d.Animated || !d.CarriesMetadata {
		t.Fatalf("orientation 6 %+v", d)
	}

	// Orientation 3 only flips: the axes stay 4x2.
	d, err = DetectImage(specOrientedJPEG(t, 3), DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if d.MediaType != attachment.MediaJPEG || d.Width != 4 || d.Height != 2 || d.Animated || !d.CarriesMetadata {
		t.Fatalf("orientation 3 %+v", d)
	}
}

// TestSpecDetectColourProfileAndEncoderMetadata is image.spec.ts "reports color
// profiles and encoder metadata as metadata". Sharp's `.withMetadata()` writes
// an sRGB iCCP profile for PNG; the same iCCP case covers it, and a tEXt
// comment pins the comment chunk of the same retained-metadata class.
func TestSpecDetectColourProfileAndEncoderMetadata(t *testing.T) {
	profiled := specICCPNG(t, 4, 2)
	d, err := DetectImage(profiled, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if !d.CarriesMetadata {
		t.Fatalf("iCCP not reported: %+v", d)
	}

	commented := specInsertPNGChunk(specFlatPNG(t, 4, 2, false), "tEXt", []byte("Comment\x00encoder metadata"))
	d, err = DetectImage(commented, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if !d.CarriesMetadata {
		t.Fatalf("tEXt not reported: %+v", d)
	}
}

// TestSpecProbeMalformedAndUnsupported is image.spec.ts "probes malformed bytes
// and unsupported formats into the same stable error".
func TestSpecProbeMalformedAndUnsupported(t *testing.T) {
	if _, err := ProbeImage([]byte{1, 2, 3}); attachment.CodeOf(err) != "INVALID_IMAGE" {
		t.Fatalf("malformed: code %q (%v)", attachment.CodeOf(err), err)
	}
	tiff := []byte("II\x2a\x00\x08\x00\x00\x00\x00\x00")
	if _, err := ProbeImage(tiff); attachment.CodeOf(err) != "INVALID_IMAGE" {
		t.Fatalf("tiff: code %q (%v)", attachment.CodeOf(err), err)
	}
}
