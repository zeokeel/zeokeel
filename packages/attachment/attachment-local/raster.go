// Go-only raster helpers standing in for the Sharp pipeline used by DSH
// normalization.ts and request-image.ts: decode, EXIF orientation (Sharp
// `.rotate()`), sRGB 8-bit conversion (`.toColourspace('srgb')`) and a
// Lanczos-3 downscale (`.resize({ withoutEnlargement: true })`) over
// golang.org/x/image/draw.

package attachmentlocal

import (
	"image"
	"image/draw"
	"math"

	xdraw "golang.org/x/image/draw"
)

// toNRGBA converts any decoded raster to 8-bit non-premultiplied RGBA.
func toNRGBA(src image.Image) *image.NRGBA {
	if n, ok := src.(*image.NRGBA); ok && n.Rect.Min == (image.Point{}) {
		return n
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Rect, src, b.Min, draw.Src)
	return dst
}

// orient applies an EXIF orientation (1-8) to an upright raster.
func orient(src *image.NRGBA, orientation int) *image.NRGBA {
	if orientation <= 1 || orientation > 8 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := w, h
	if orientation >= 5 {
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch orientation {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			copy(dst.Pix[dst.PixOffset(dx, dy):dst.PixOffset(dx, dy)+4], src.Pix[src.PixOffset(x, y):src.PixOffset(x, y)+4])
		}
	}
	return dst
}

// lanczos3 is libvips' default reduce kernel (Sharp `kernel: 'lanczos3'`).
var lanczos3 = &xdraw.Kernel{Support: 3, At: func(t float64) float64 {
	if t < 0 {
		t = -t
	}
	if t == 0 {
		return 1
	}
	if t >= 3 {
		return 0
	}
	pt := math.Pi * t
	return 3 * math.Sin(pt) * math.Sin(pt/3) / (pt * pt)
}}

// resize downscales with a Lanczos-3 kernel over premultiplied alpha, as
// libvips does; sizes at or above the source return the source.
func resize(src *image.NRGBA, width, height int) *image.NRGBA {
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	if width >= sw && height >= sh {
		return src
	}
	width, height = min(width, sw), min(height, sh)
	premultiplied := image.NewRGBA(image.Rect(0, 0, width, height))
	lanczos3.Scale(premultiplied, premultiplied.Rect, src, src.Rect, xdraw.Src, nil)
	dst := image.NewNRGBA(premultiplied.Rect)
	draw.Draw(dst, dst.Rect, premultiplied, image.Point{}, draw.Src)
	return dst
}

// flattenOpaque drops alpha for JPEG output.
func flattenOpaque(src *image.NRGBA) *image.RGBA {
	dst := image.NewRGBA(src.Rect)
	for i := 0; i < len(src.Pix); i += 4 {
		dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = src.Pix[i], src.Pix[i+1], src.Pix[i+2], 0xff
	}
	return dst
}
