// Round-trip and size tests for the Go-only lossless WebP encoder
// (webp_encode.go): the bytes must decode to exactly the source pixels
// through golang.org/x/image/webp, and the file must be recognized as a
// normalizable WebP attachment.

package attachmentlocal

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/image/webp"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

func nrgbaImage(width, height int, paint func(x, y int) color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, paint(x, y))
		}
	}
	return img
}

func gradientWithAlpha(width, height int) *image.NRGBA {
	return nrgbaImage(width, height, func(x, y int) color.NRGBA {
		return color.NRGBA{R: uint8(x * 255 / width), G: uint8(y * 255 / height), B: uint8((x + y) % 256), A: uint8(64 + (x*191)/width)}
	})
}

func flatScreenshot(width, height int) *image.NRGBA {
	return nrgbaImage(width, height, func(x, y int) color.NRGBA {
		switch {
		case y < height/3:
			return color.NRGBA{R: 240, G: 240, B: 245, A: 255}
		case y < 2*height/3 && x > width/4 && x < 3*width/4:
			return color.NRGBA{R: 30, G: 90, B: 200, A: 128}
		case x%17 == 0:
			return color.NRGBA{R: 20, G: 20, B: 20, A: 255}
		default:
			return color.NRGBA{R: 250, G: 250, B: 250, A: 0}
		}
	})
}

func randomNoise(width, height int, seed int64) *image.NRGBA {
	random := rand.New(rand.NewSource(seed))
	return nrgbaImage(width, height, func(x, y int) color.NRGBA {
		return color.NRGBA{R: uint8(random.Intn(256)), G: uint8(random.Intn(256)), B: uint8(random.Intn(256)), A: uint8(random.Intn(256))}
	})
}

// TestLosslessWebPRoundTrip decodes the encoder's output back to pixels and
// compares every channel.
func TestLosslessWebPRoundTrip(t *testing.T) {
	cases := map[string]*image.NRGBA{
		"gradient-alpha": gradientWithAlpha(61, 37),
		"screenshot":     flatScreenshot(120, 90),
		"noise":          randomNoise(23, 19, 7),
		"single-pixel":   nrgbaImage(1, 1, func(int, int) color.NRGBA { return color.NRGBA{R: 9, G: 8, B: 7, A: 6} }),
		"single-row":     nrgbaImage(300, 1, func(x, _ int) color.NRGBA { return color.NRGBA{R: 1, G: 2, B: 3, A: uint8(x % 256)} }),
		"two-colours": nrgbaImage(64, 64, func(x, y int) color.NRGBA {
			if (x+y)%2 == 0 {
				return color.NRGBA{R: 255, A: 255}
			}
			return color.NRGBA{B: 255, A: 255}
		}),
		"wide-run": nrgbaImage(4097, 2, func(x, _ int) color.NRGBA { return color.NRGBA{R: uint8(x / 4096 * 255), A: 200} }),
	}
	for name, source := range cases {
		encoded, err := encodeWebPLossless(source)
		if err != nil {
			t.Fatalf("%s: encode: %v", name, err)
		}
		decoded, err := webp.Decode(bytes.NewReader(encoded))
		if err != nil {
			t.Fatalf("%s: decode: %v", name, err)
		}
		if decoded.Bounds().Dx() != source.Rect.Dx() || decoded.Bounds().Dy() != source.Rect.Dy() {
			t.Fatalf("%s: bounds %v", name, decoded.Bounds())
		}
		for y := 0; y < source.Rect.Dy(); y++ {
			for x := 0; x < source.Rect.Dx(); x++ {
				want := source.NRGBAAt(x, y)
				got := color.NRGBAModel.Convert(decoded.At(decoded.Bounds().Min.X+x, decoded.Bounds().Min.Y+y)).(color.NRGBA)
				if got != want {
					t.Fatalf("%s: pixel %d,%d is %v, want %v", name, x, y, got, want)
				}
			}
		}
	}
}

// TestLosslessWebPIsANormalizableAttachment pins the container facts the
// attachment store verifies: WebP, matching extent, alpha as recorded.
func TestLosslessWebPIsANormalizableAttachment(t *testing.T) {
	for name, source := range map[string]*image.NRGBA{
		"alpha":  gradientWithAlpha(31, 17),
		"opaque": nrgbaImage(8, 8, func(int, int) color.NRGBA { return color.NRGBA{R: 10, G: 20, B: 30, A: 255} }),
	} {
		encoded, err := encodeWebPLossless(source)
		if err != nil {
			t.Fatalf("%s: encode: %v", name, err)
		}
		if len(encoded) < 12 || string(encoded[:4]) != "RIFF" || string(encoded[8:12]) != "WEBP" || string(encoded[12:16]) != "VP8L" {
			t.Fatalf("%s: not a VP8L WebP container", name)
		}
		if size := len(encoded); size%2 != 0 {
			t.Fatalf("%s: RIFF size %d is not even", name, size)
		}
		detected, err := DetectImage(encoded, DecodedImageLimits{})
		if err != nil {
			t.Fatalf("%s: detect: %v", name, err)
		}
		wantAlpha := name == "alpha"
		if detected.MediaType != attachment.MediaWebP || detected.Width != source.Rect.Dx() || detected.Height != source.Rect.Dy() ||
			detected.HasAlpha != wantAlpha || detected.Animated || detected.CarriesMetadata || detected.Depth != "uchar" || detected.Space != "srgb" {
			t.Fatalf("%s: detected %+v", name, detected)
		}
	}
}

// TestLosslessWebPAgainstLibwebp checks the bitstream with a real libwebp
// decoder when one is installed (`python3` with Pillow's WebP support). The Go
// decoder is permissive in places, so a strict decoder is the meaningful
// compatibility check; it is skipped when the tooling is absent.
func TestLosslessWebPAgainstLibwebp(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 for the libwebp cross-check")
	}
	probe := exec.Command(python, "-c", "from PIL import Image; assert Image.open")
	if output, err := probe.CombinedOutput(); err != nil {
		t.Skipf("no Pillow for the libwebp cross-check: %s", output)
	}
	directory := t.TempDir()
	for name, source := range map[string]*image.NRGBA{
		"gradient": gradientWithAlpha(97, 53),
		"flat":     flatScreenshot(300, 200),
		"noise":    randomNoise(64, 64, 13),
		"one":      nrgbaImage(1, 1, func(int, int) color.NRGBA { return color.NRGBA{R: 9, G: 8, B: 7, A: 6} }),
	} {
		encoded, err := encodeWebPLossless(source)
		if err != nil {
			t.Fatalf("%s: encode: %v", name, err)
		}
		webpPath := filepath.Join(directory, name+".webp")
		if err := os.WriteFile(webpPath, encoded, 0o600); err != nil {
			t.Fatal(err)
		}
		// libwebp's decoded pixels are compared with the source raster, dumped
		// by the same Python process as raw RGBA.
		script := `
import sys
from PIL import Image
path = sys.argv[1]
image = Image.open(path).convert("RGBA")
sys.stdout.buffer.write(image.tobytes())
`
		command := exec.Command(python, "-c", script, webpPath)
		decoded, err := command.Output()
		if err != nil {
			t.Fatalf("%s: libwebp decode: %v", name, err)
		}
		want := make([]byte, 0, len(decoded))
		for y := 0; y < source.Rect.Dy(); y++ {
			for x := 0; x < source.Rect.Dx(); x++ {
				pixel := source.NRGBAAt(x, y)
				want = append(want, pixel.R, pixel.G, pixel.B, pixel.A)
			}
		}
		if !bytes.Equal(decoded, want) {
			t.Fatalf("%s: libwebp pixels differ from the source (%d vs %d bytes)", name, len(decoded), len(want))
		}
	}
}

// TestLosslessWebPCompressesFlatContent pins that the RLE pass keeps a flat
// screenshot far smaller than an uncompressed literal stream, and compares it
// with the PNG encoder the deviation used before.
func TestLosslessWebPCompressesFlatContent(t *testing.T) {
	source := flatScreenshot(600, 400)
	encoded, err := encodeWebPLossless(source)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, source); err != nil {
		t.Fatalf("png: %v", err)
	}
	literalFloor := source.Rect.Dx() * source.Rect.Dy() * 4 / 8
	if len(encoded) >= literalFloor {
		t.Fatalf("webp %d bytes is not below the literal floor %d", len(encoded), literalFloor)
	}
	if len(encoded) > pngBytes.Len()*2 {
		t.Fatalf("webp %d bytes is far larger than png %d", len(encoded), pngBytes.Len())
	}
	t.Logf("screenshot: webp %d bytes, png %d bytes", len(encoded), pngBytes.Len())
}
