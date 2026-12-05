// Port of DSH packages/attachment/attachment-local/tests/normalization.spec.ts.
//
// DSH drives `normalizeImage` with Sharp-built sources and asserts on libvips
// output; here the sources come from the Sharp-free fixture set and every
// assertion is either a header fact of the produced bytes, an exact byte
// comparison (pass-through / idempotence), or a pixel statistic computed with
// the standard library decoder. The re-encoded bytes are the Go encoders'
// own, so no case asserts a libwebp/libjpeg byte length.

package attachmentlocal

import (
	"bytes"
	"image/color"
	"image/jpeg"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// specPolicy is the spec's POLICY constant.
var specPolicy = NormalizationPolicy{MaxPixels: 2048 * 2048, MaxDimension: 8192, MaxBytes: 4 * 1024 * 1024}

func specPolicyWith(maxPixels, maxDimension, maxBytes int) NormalizationPolicy {
	return NormalizationPolicy{MaxPixels: maxPixels, MaxDimension: maxDimension, MaxBytes: maxBytes}
}

// TestSpecCanPassThroughNormalization is normalization.spec.ts "accepts an
// in-budget clean PNG/JPEG/WebP and refuses GIF, animation, metadata,
// oversized edges, and oversized bytes".
func TestSpecCanPassThroughNormalization(t *testing.T) {
	clean := DetectedImage{Depth: "uchar", Space: "srgb"}
	cases := []struct {
		name  string
		d     DetectedImage
		bytes int
		want  bool
	}{
		{"clean png", DetectedImage{MediaType: attachment.MediaPNG, Width: 8192, Height: 4, Depth: clean.Depth, Space: clean.Space}, 100, true},
		{"gif", DetectedImage{MediaType: attachment.MediaGIF, Width: 4, Height: 4, Depth: clean.Depth, Space: clean.Space}, 100, false},
		{"animated webp", DetectedImage{MediaType: attachment.MediaWebP, Width: 4, Height: 4, Animated: true, Depth: clean.Depth, Space: clean.Space}, 100, false},
		{"metadata jpeg", DetectedImage{MediaType: attachment.MediaJPEG, Width: 4, Height: 4, CarriesMetadata: true, Depth: clean.Depth, Space: clean.Space}, 100, false},
		{"ushort png", DetectedImage{MediaType: attachment.MediaPNG, Width: 4, Height: 4, Depth: "ushort", Space: clean.Space}, 100, false},
		{"rgb16 png", DetectedImage{MediaType: attachment.MediaPNG, Width: 4, Height: 4, Depth: clean.Depth, Space: "rgb16"}, 100, false},
		{"pixel budget", DetectedImage{MediaType: attachment.MediaJPEG, Width: 2049, Height: 2048, Depth: clean.Depth, Space: clean.Space}, 100, false},
		{"edge budget", DetectedImage{MediaType: attachment.MediaJPEG, Width: 8193, Height: 4, Depth: clean.Depth, Space: clean.Space}, 100, false},
		{"byte budget", DetectedImage{MediaType: attachment.MediaWebP, Width: 4, Height: 4, Depth: clean.Depth, Space: clean.Space}, specPolicy.MaxBytes + 1, false},
	}
	for _, test := range cases {
		if got := CanPassThroughNormalization(test.d, test.bytes, specPolicy); got != test.want {
			t.Errorf("%s: %v", test.name, got)
		}
	}
}

// TestSpecNormalizePassesThroughByteIdentically is normalization.spec.ts
// "passes an already-normalized source through byte-identically".
func TestSpecNormalizePassesThroughByteIdentically(t *testing.T) {
	data := specFlatWebP(t, 6, 4, false)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := NormalizeImage(data, detected, specPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(normalized.Data, data) {
		t.Fatal("pass-through changed bytes")
	}
	if normalized.MediaType != attachment.MediaWebP || normalized.Width != 6 || normalized.Height != 4 {
		t.Fatalf("%+v", normalized)
	}
}

// TestSpecNormalizeConverts16BitPNG is normalization.spec.ts "converts a 16-bit
// %s-channel PNG to 8-bit sRGB without passthrough" (channels 3 and 4).
func TestSpecNormalizeConverts16BitPNG(t *testing.T) {
	for _, channels := range []int{3, 4} {
		alpha := channels == 4
		data := spec16BitPNG(7, 5, alpha)
		detected, err := DetectImage(data, DecodedImageLimits{})
		if err != nil {
			t.Fatal(err)
		}
		if detected.Depth != "ushort" || detected.Space != "rgb16" || detected.HasAlpha != alpha {
			t.Fatalf("%d channels: %+v", channels, detected)
		}
		normalized, err := NormalizeImage(data, detected, specPolicy)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(normalized.Data, data) {
			t.Fatal("16-bit PNG passed through")
		}
		output, err := DetectImage(normalized.Data, DecodedImageLimits{})
		if err != nil {
			t.Fatal(err)
		}
		if output.Depth != "uchar" || output.Space != "srgb" || output.HasAlpha != alpha ||
			output.Width != 7 || output.Height != 5 {
			t.Fatalf("%d channels: %+v", channels, output)
		}
	}
}

// TestSpecNormalizeDownscalesOversizedOpaquePNG is normalization.spec.ts
// "downscales an oversized opaque PNG to the long-edge target as JPEG".
func TestSpecNormalizeDownscalesOversizedOpaquePNG(t *testing.T) {
	data := specFlatPNG(t, 10, 6, false)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	budget := specPolicyWith(specPolicy.MaxPixels, 5, specPolicy.MaxBytes)
	normalized, err := NormalizeImage(data, detected, budget)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MediaType != attachment.MediaJPEG || normalized.Width != 5 || normalized.Height != 3 {
		t.Fatalf("%+v", normalized)
	}
	output, err := DetectImage(normalized.Data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if output.MediaType != attachment.MediaJPEG || output.Width != 5 || output.Height != 3 ||
		output.Animated || output.CarriesMetadata || output.Depth != "uchar" || output.Space != "srgb" {
		t.Fatalf("%+v", output)
	}
	again, err := NormalizeImage(data, detected, budget)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again.Data, normalized.Data) {
		t.Fatal("second normalization differs")
	}
}

// TestSpecNormalizeIsIdempotent is normalization.spec.ts "re-encodes the
// normalized output of a resize into itself (idempotence)".
func TestSpecNormalizeIsIdempotent(t *testing.T) {
	data := specFlatPNG(t, 10, 6, false)
	budget := specPolicyWith(specPolicy.MaxPixels, 5, specPolicy.MaxBytes)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := NormalizeImage(data, detected, budget)
	if err != nil {
		t.Fatal(err)
	}
	secondDetected, err := DetectImage(first.Data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := NormalizeImage(first.Data, secondDetected, budget)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(second.Data, first.Data) {
		t.Fatal("normalization is not idempotent")
	}
}

// TestSpecNormalizeReencodesGIF is normalization.spec.ts "always re-encodes GIF
// as a single still frame".
func TestSpecNormalizeReencodesGIF(t *testing.T) {
	data := specFlatGIF(t, 6, 4)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	// Gifload always decodes to RGBA, so a GIF re-encodes on the WebP ladder.
	if !detected.HasAlpha {
		t.Fatal("GIF should report alpha")
	}
	normalized, err := NormalizeImage(data, detected, specPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MediaType != attachment.MediaWebP {
		t.Fatalf("%+v", normalized)
	}
	output, err := DetectImage(normalized.Data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if output.Width != 6 || output.Height != 4 || output.Animated || output.CarriesMetadata ||
		output.Depth != "uchar" || output.Space != "srgb" {
		t.Fatalf("%+v", output)
	}
}

// TestSpecNormalizeKeepsTransparentSourceOnWebPLadder is normalization.spec.ts
// "keeps a transparent source on the WebP ladder".
func TestSpecNormalizeKeepsTransparentSourceOnWebPLadder(t *testing.T) {
	data := specFlatWebP(t, 9, 5, true)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := NormalizeImage(data, detected, specPolicyWith(specPolicy.MaxPixels, 4, specPolicy.MaxBytes))
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MediaType != attachment.MediaWebP || normalized.Width != 4 || normalized.Height != 2 {
		t.Fatalf("%+v", normalized)
	}
	output, err := DetectImage(normalized.Data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if !output.HasAlpha {
		t.Fatalf("alpha dropped: %+v", output)
	}
}

// TestSpecNormalizeAcceptsOmittedOpaqueAlpha is normalization.spec.ts "accepts
// WebP output that omits an all-opaque source alpha plane". The source keeps a
// PNG alpha band (colour type 6) like Sharp's 4-channel input, while the
// encoder drops the plane because every sample is opaque.
func TestSpecNormalizeAcceptsOmittedOpaqueAlpha(t *testing.T) {
	const width, height = 64, 32
	pixels := specComplexAlpha(width, height, true, 0x2545f491)
	data := specOpaqueAlphaPNG(width, height, pixels)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if !detected.HasAlpha {
		t.Fatalf("source alpha band missing: %+v", detected)
	}
	normalized, err := NormalizeImage(data, detected, specPolicyWith(specPolicy.MaxPixels, 32, specPolicy.MaxBytes))
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MediaType != attachment.MediaWebP || normalized.Width != 32 || normalized.Height != 16 {
		t.Fatalf("%+v", normalized)
	}
	output, err := DetectImage(normalized.Data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if output.HasAlpha {
		t.Fatalf("opaque plane kept: %+v", output)
	}
}

// TestSpecNormalizeKeepsSmallestTransparentLadderOutput is
// normalization.spec.ts "keeps the smallest transparent ladder output above an
// unreachable byte target without shrinking".
func TestSpecNormalizeKeepsSmallestTransparentLadderOutput(t *testing.T) {
	const side = 128
	pixels := make([]uint8, side*side*4)
	noise := specNoiseRGB(side, side, 0x2545f491)
	for pixel := 0; pixel < side*side; pixel++ {
		copy(pixels[pixel*4:pixel*4+3], noise[pixel*3:pixel*3+3])
		pixels[pixel*4+3] = uint8(pixel & 0xff)
	}
	data := specOpaqueAlphaPNG(side, side, pixels)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := NormalizeImage(data, detected, specPolicyWith(specPolicy.MaxPixels, side, 1024))
	if err != nil {
		t.Fatal(err)
	}
	if len(normalized.Data) <= 1024 {
		t.Fatalf("output %d bytes fits the target", len(normalized.Data))
	}
	if normalized.MediaType != attachment.MediaWebP || normalized.Width != side || normalized.Height != side {
		t.Fatalf("%+v", normalized)
	}
	output, err := DetectImage(normalized.Data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if !output.HasAlpha || output.Depth != "uchar" || output.Space != "srgb" {
		t.Fatalf("%+v", output)
	}
}

// TestSpecNormalizeReencodesPhotographicJPEG is normalization.spec.ts
// "re-encodes an oversized photographic JPEG as JPEG".
func TestSpecNormalizeReencodesPhotographicJPEG(t *testing.T) {
	data := specNoiseJPEG(t, 64, 32, 0x2545f491)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := NormalizeImage(data, detected, specPolicyWith(specPolicy.MaxPixels, 32, specPolicy.MaxBytes))
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MediaType != attachment.MediaJPEG || normalized.Width != 32 || normalized.Height != 16 {
		t.Fatalf("%+v", normalized)
	}
}

// TestSpecNormalizeReencodesOpaqueGradient is normalization.spec.ts "re-encodes
// an opaque gradient PNG as JPEG within the byte target".
func TestSpecNormalizeReencodesOpaqueGradient(t *testing.T) {
	const side = 256
	data := specGradientPNG(t, side)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	budget := specPolicyWith(specPolicy.MaxPixels, 128, specPolicy.MaxBytes)
	normalized, err := NormalizeImage(data, detected, budget)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MediaType != attachment.MediaJPEG {
		t.Fatalf("%+v", normalized)
	}
	if normalized.Width != 128 || normalized.Height != 128 {
		t.Fatalf("%+v", normalized)
	}
	if len(normalized.Data) > budget.MaxBytes {
		t.Fatalf("%d bytes", len(normalized.Data))
	}
}

// TestSpecNormalizeKeepsSmallestOpaqueLadderOutput is normalization.spec.ts
// "keeps the smallest opaque ladder output above an unreachable byte target".
func TestSpecNormalizeKeepsSmallestOpaqueLadderOutput(t *testing.T) {
	data := specNoisePNG(t, 64, 64, 0x2545f491)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := NormalizeImage(data, detected, specPolicyWith(specPolicy.MaxPixels, 2048, 512))
	if err != nil {
		t.Fatal(err)
	}
	if len(normalized.Data) <= 512 {
		t.Fatalf("output %d bytes fits the target", len(normalized.Data))
	}
	if normalized.MediaType != attachment.MediaJPEG || normalized.Width != 64 || normalized.Height != 64 {
		t.Fatalf("%+v", normalized)
	}
}

// TestSpecNormalizeBakesOrientationAndStripsMetadata is normalization.spec.ts
// "re-encodes an in-budget oriented JPEG, baking rotation and stripping
// metadata".
func TestSpecNormalizeBakesOrientationAndStripsMetadata(t *testing.T) {
	data := specOrientedJPEG(t, 6)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	// Orientation 6 rotates 90 degrees: the perceived source is 2x4.
	if detected.Width != 2 || detected.Height != 4 || !detected.CarriesMetadata {
		t.Fatalf("%+v", detected)
	}
	normalized, err := NormalizeImage(data, detected, specPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(normalized.Data, data) {
		t.Fatal("oriented JPEG passed through")
	}
	if normalized.Width != 2 || normalized.Height != 4 {
		t.Fatalf("%+v", normalized)
	}
	output, err := DetectImage(normalized.Data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if output.Width != 2 || output.Height != 4 || output.CarriesMetadata {
		t.Fatalf("%+v", output)
	}
}

// TestSpecNormalizeStripsColourProfile is normalization.spec.ts "re-encodes an
// in-budget image with an ICC profile and strips the profile".
func TestSpecNormalizeStripsColourProfile(t *testing.T) {
	data := specICCPNG(t, 4, 2)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if !detected.CarriesMetadata {
		t.Fatalf("%+v", detected)
	}
	normalized, err := NormalizeImage(data, detected, specPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(normalized.Data, data) {
		t.Fatal("profiled PNG passed through")
	}
	output, err := DetectImage(normalized.Data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if output.CarriesMetadata {
		t.Fatalf("%+v", output)
	}
}

// TestSpecNormalizeMapsEncoderFaultToStorageFailure is normalization.spec.ts
// "maps an encoder fault on undecodable bytes to a storage failure".
func TestSpecNormalizeMapsEncoderFaultToStorageFailure(t *testing.T) {
	detected := DetectedImage{
		MediaType: attachment.MediaPNG, Width: 5000, Height: 5000,
		Depth: "ushort", Space: "rgb16", HasAlpha: true,
	}
	_, err := NormalizeImage([]byte{1, 2, 3}, detected, specPolicy)
	if attachment.CodeOf(err) != "ATTACHMENT_WRITE_FAILED" {
		t.Fatalf("code %q (%v)", attachment.CodeOf(err), err)
	}
	const message = "The 16-bit PNG could not be converted to the normalized 8-bit sRGB form."
	if err.Error() != message {
		t.Fatalf("message %q", err.Error())
	}
}

// TestSpecNormalizeDescribesFailedConversionWithoutEncoderError is
// normalization.spec.ts "describes a failed %s conversion without exposing the
// encoder error" (a float PNG and a uchar JPEG).
func TestSpecNormalizeDescribesFailedConversionWithoutEncoderError(t *testing.T) {
	cases := []struct {
		source string
		d      DetectedImage
	}{
		{"float PNG", DetectedImage{MediaType: attachment.MediaPNG, Depth: "float", Space: "srgb", Width: 5000, Height: 5000}},
		{"uchar JPEG", DetectedImage{MediaType: attachment.MediaJPEG, Depth: "uchar", Space: "srgb", Width: 5000, Height: 5000}},
	}
	for _, test := range cases {
		_, err := NormalizeImage([]byte{1, 2, 3}, test.d, specPolicy)
		if attachment.CodeOf(err) != "ATTACHMENT_WRITE_FAILED" {
			t.Fatalf("%s: code %q (%v)", test.source, attachment.CodeOf(err), err)
		}
		want := "The " + test.source + " could not be converted to the normalized 8-bit sRGB form."
		if err.Error() != want {
			t.Fatalf("%s: message %q", test.source, err.Error())
		}
	}
}

// TestSpecNormalizeDownscalesByTotalPixels is normalization.spec.ts "downscales
// by total pixels so an extreme aspect ratio keeps its short edge".
func TestSpecNormalizeDownscalesByTotalPixels(t *testing.T) {
	data := specFlatPNG(t, 10, 40, false)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := NormalizeImage(data, detected, specPolicyWith(100, 8192, specPolicy.MaxBytes))
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MediaType != attachment.MediaJPEG || normalized.Width != 5 || normalized.Height != 20 {
		t.Fatalf("%+v", normalized)
	}
}

// TestSpecNormalizeCapsLongEdgeAfterPixelBudget is normalization.spec.ts "caps
// the long edge after the total-pixel budget".
func TestSpecNormalizeCapsLongEdgeAfterPixelBudget(t *testing.T) {
	data := specFlatPNG(t, 4, 64, false)
	detected, err := DetectImage(data, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := NormalizeImage(data, detected, specPolicyWith(10_000, 16, specPolicy.MaxBytes))
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MediaType != attachment.MediaJPEG || normalized.Width != 1 || normalized.Height != 16 {
		t.Fatalf("%+v", normalized)
	}
}

// TestSpecNormalizeKeepsTextScreenshotReadable is normalization.spec.ts "keeps
// an antialiased text screenshot readable on the JPEG ladder". DSH renders an
// SVG text layer with Sharp; the Sharp-free fixture paints the same contrast
// range (dark glyph cores on white paper), and the assertion is the greyscale
// min/max of the decoded ladder output.
func TestSpecNormalizeKeepsTextScreenshotReadable(t *testing.T) {
	source := specTextScreenshotPNG(t, 1024, 512)
	detected, err := DetectImage(source, DecodedImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := NormalizeImage(source, detected, specPolicyWith(specPolicy.MaxPixels, 512, specPolicy.MaxBytes))
	if err != nil {
		t.Fatal(err)
	}
	if normalized.MediaType != attachment.MediaJPEG || normalized.Width != 512 || normalized.Height != 256 {
		t.Fatalf("%+v", normalized)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(normalized.Data))
	if err != nil {
		t.Fatal(err)
	}
	minimum, maximum := 255, 0
	bounds := decoded.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			value := int(color.GrayModel.Convert(decoded.At(x, y)).(color.Gray).Y)
			if value < minimum {
				minimum = value
			}
			if value > maximum {
				maximum = value
			}
		}
	}
	if minimum >= 80 {
		t.Fatalf("darkest pixel %d: glyphs lost", minimum)
	}
	if maximum <= 240 {
		t.Fatalf("lightest pixel %d: paper lost", maximum)
	}
}
