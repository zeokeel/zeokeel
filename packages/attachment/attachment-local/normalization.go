// Port of DSH packages/attachment/attachment-local/src/normalization.ts.
//
// Deterministic provider-independent image normalization. Pass-through is
// byte-identical to DSH (same attachment ids); re-encoded output uses the Go
// encoders (encoding.go), so its bytes differ from DSH's.

package attachmentlocal

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// NormalizationPolicy is the deployment-resolved normalization policy.
type NormalizationPolicy struct {
	MaxPixels    int
	MaxDimension int
	MaxBytes     int
}

// NormalizedImage is normalized bytes beside the reference facts.
type NormalizedImage struct {
	Data      []byte
	MediaType attachment.ImageMediaType
	Width     int
	Height    int
}

// CanPassThroughNormalization reports whether bytes already satisfy
// normalization.
func CanPassThroughNormalization(d DetectedImage, bytes int, policy NormalizationPolicy) bool {
	return d.MediaType != attachment.MediaGIF && !d.Animated && !d.CarriesMetadata &&
		d.Depth == "uchar" && d.Space == "srgb" && bytes <= policy.MaxBytes &&
		d.Width*d.Height <= policy.MaxPixels && max(d.Width, d.Height) <= policy.MaxDimension
}

func verifyNormalizedImage(img NormalizedImage, expectedAlpha *bool) (NormalizedImage, error) {
	d, err := DetectImage(img.Data, DecodedImageLimits{})
	if err != nil || d.MediaType != img.MediaType || d.Width != img.Width || d.Height != img.Height ||
		d.Animated || d.CarriesMetadata || d.Depth != "uchar" || d.Space != "srgb" || !encodedAlphaIsCompatible(expectedAlpha, d) {
		return img, attachment.NewAttachmentError("Image normalization did not produce a single-frame 8-bit sRGB image with matching metadata.", "ATTACHMENT_WRITE_FAILED", nil)
	}
	return img, nil
}

func initialDimensions(d DetectedImage, policy NormalizationPolicy) attachment.Dimensions {
	budgeted := attachment.RequestImageDimensions(d.Width, d.Height, float64(policy.MaxPixels), math.Inf(1), math.Inf(1))
	longEdge := max(budgeted.Width, budgeted.Height)
	if longEdge <= policy.MaxDimension {
		return budgeted
	}
	scale := float64(policy.MaxDimension) / float64(longEdge)
	return attachment.Dimensions{
		Width:  max(1, int(math.Floor(float64(budgeted.Width)*scale))),
		Height: max(1, int(math.Floor(float64(budgeted.Height)*scale))),
	}
}

// fitInside is Sharp's `fit: 'inside'` box for a source inside width×height.
func fitInside(sw, sh, width, height int) (int, int) {
	if sw <= width && sh <= height {
		return sw, sh
	}
	if float64(width)/float64(sw) < float64(height)/float64(sh) {
		return width, max(1, int(math.Round(float64(sh)*float64(width)/float64(sw))))
	}
	return max(1, int(math.Round(float64(sw)*float64(height)/float64(sh)))), height
}

// NormalizeImage produces the persisted normalized version of one source.
func NormalizeImage(data []byte, d DetectedImage, policy NormalizationPolicy) (NormalizedImage, error) {
	if CanPassThroughNormalization(d, len(data), policy) {
		return NormalizedImage{data, d.MediaType, d.Width, d.Height}, nil
	}
	result, err := func() (NormalizedImage, error) {
		size := initialDimensions(d, policy)
		decoded, err := decodeRaster(data, d.MediaType)
		if err != nil {
			return NormalizedImage{}, err
		}
		raster := orient(toNRGBA(decoded), d.orientation)
		w, h := fitInside(raster.Rect.Dx(), raster.Rect.Dy(), size.Width, size.Height)
		raster = resize(raster, w, h)
		chosen, _, err := EncodeFirstWithinLimit(EncodingLadder(raster, d.HasAlpha), policy.MaxBytes)
		if err != nil {
			return NormalizedImage{}, err
		}
		var expected *bool
		if d.MediaType != attachment.MediaGIF {
			expected = &d.HasAlpha
		}
		return verifyNormalizedImage(NormalizedImage(chosen), expected)
	}()
	if err == nil {
		return result, nil
	}
	var attachmentErr *attachment.AttachmentError
	if errors.As(err, &attachmentErr) {
		return NormalizedImage{}, err
	}
	var source string
	if d.MediaType == attachment.MediaPNG && d.Depth != "uchar" {
		depth := d.Depth
		if depth == "ushort" {
			depth = "16-bit"
		}
		source = depth + " PNG"
	} else {
		source = d.Depth + " " + strings.ToUpper(strings.TrimPrefix(string(d.MediaType), "image/"))
	}
	return NormalizedImage{}, attachment.NewAttachmentError(fmt.Sprintf("The %s could not be converted to the normalized 8-bit sRGB form.", source), "ATTACHMENT_WRITE_FAILED", err)
}
