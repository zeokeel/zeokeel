package attachmentlocal

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"os"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// Samples in testdata/ were written by libwebp (Pillow): a 40×24 gradient,
// lossy opaque, lossless/lossy with alpha (right half alpha 64), and a
// two-frame animations (lossless; lossy with ALPH) whose first frame is the alpha image.
func readWebP(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWebPDecode(t *testing.T) {
	for _, c := range []struct {
		name     string
		alpha    bool
		animated bool
	}{
		{"opaque.lossy.webp", false, false},
		{"alpha.lossless.webp", true, false},
		{"alpha.lossy.webp", true, false},
		{"animated.webp", true, true},
		{"animated.lossy.webp", true, true},
	} {
		data := readWebP(t, c.name)
		d, err := DetectImage(data, DecodedImageLimits{})
		if err != nil || d.MediaType != attachment.MediaWebP || d.Width != 40 || d.Height != 24 || d.Animated != c.animated {
			t.Fatalf("%s: %+v %v", c.name, d, err)
		}
		decoded, err := decodeRaster(data, attachment.MediaWebP)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if decoded.Bounds().Dx() != 40 || decoded.Bounds().Dy() != 24 {
			t.Fatalf("%s: bounds %v", c.name, decoded.Bounds())
		}
		if c.alpha {
			left := color.NRGBAModel.Convert(decoded.At(decoded.Bounds().Min.X+5, decoded.Bounds().Min.Y+5)).(color.NRGBA)
			right := color.NRGBAModel.Convert(decoded.At(decoded.Bounds().Min.X+35, decoded.Bounds().Min.Y+5)).(color.NRGBA)
			if left.A < 250 || right.A < 54 || right.A > 74 {
				t.Fatalf("%s: alpha %v %v", c.name, left, right)
			}
		}
	}
	if _, err := decodeRaster(readWebP(t, "opaque.lossy.webp")[:100], attachment.MediaWebP); err == nil {
		t.Fatal("truncated WebP decoded")
	}
}

func TestWebPNormalizationAndRequest(t *testing.T) {
	store, _ := newStore(t)
	// A clean still WebP passes through byte-for-byte (same id as DSH).
	still := readWebP(t, "opaque.lossy.webp")
	ref, err := store.SaveImage(attachment.SaveImageAttachment{Data: still, MediaType: attachment.MediaWebP})
	if err != nil {
		t.Fatal(err)
	}
	if ref.MediaType != attachment.MediaWebP || string(ref.AttachmentID) != "sha256:"+sha(still) {
		t.Fatalf("pass-through %+v", ref)
	}
	// Request resizing decodes it: opaque → JPEG.
	small := attachment.ImageRequestTarget{Width: 20, Height: 20, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20}
	request, err := store.ReadImageRequest(context.Background(), ref, small)
	if err != nil || request.MediaType != attachment.MediaJPEG || request.Width != 20 || request.Height != 12 {
		t.Fatalf("request %+v %v", request, err)
	}
	// An animated WebP is re-encoded from its first frame; alpha stays WebP.
	store.NormalizationPolicy.MaxPixels = 300
	animated, err := store.SaveImage(attachment.SaveImageAttachment{Data: readWebP(t, "animated.webp"), MediaType: attachment.MediaWebP})
	if err != nil {
		t.Fatal(err)
	}
	if animated.MediaType != attachment.MediaWebP || animated.Width*animated.Height > 300 {
		t.Fatalf("animated %+v", animated)
	}
	stored, err := store.ReadImage(context.Background(), animated)
	if err != nil {
		t.Fatal(err)
	}
	img, _, err := image.Decode(bytes.NewReader(stored.Data))
	if err != nil {
		t.Fatal(err)
	}
	// First frame: opaque left half, translucent right half (not frame 2's
	// opaque green).
	right := color.NRGBAModel.Convert(img.At(img.Bounds().Dx()-2, 2)).(color.NRGBA)
	if right.A > 100 {
		t.Fatalf("first frame not used: %v", right)
	}
}

func TestResizeLanczosPremultiplied(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < len(src.Pix); i += 4 {
		// Fully transparent red must not bleed colour into the result.
		if (i/4)%2 == 0 {
			copy(src.Pix[i:], []byte{255, 0, 0, 0})
		} else {
			copy(src.Pix[i:], []byte{0, 0, 255, 255})
		}
	}
	dst := resize(src, 2, 2)
	if dst.Rect.Dx() != 2 || dst.Rect.Dy() != 2 {
		t.Fatal(dst.Rect)
	}
	for i := 0; i < len(dst.Pix); i += 4 {
		if p := dst.Pix[i : i+4]; p[0] > 8 || p[2] < 247 || p[3] < 100 || p[3] > 155 {
			t.Fatalf("pixel %v", p)
		}
	}
	if resize(src, 8, 8) != src {
		t.Fatal("no enlargement")
	}
}
