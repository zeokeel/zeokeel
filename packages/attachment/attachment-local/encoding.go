// Port of DSH packages/attachment/attachment-local/src/encoding.ts.
//
// Shared quality ladder and lazy candidate execution. As in DSH, a source that
// carries alpha becomes lossy WebP and everything else becomes JPEG. The WebP
// encoder is the Go-only VP8 writer in webp_lossy.go, one candidate per ladder
// quality; the lossless VP8L writer in webp_encode.go still produces the alpha
// plane of those files and remains the JPEG-free fallback the tests use.

package attachmentlocal

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// ImageEncodingQualities is the shared ladder for both encoders.
var ImageEncodingQualities = []int{85, 75, 60}

// WebPEncodingEffort is DSH's fixed lossy-WebP effort (part of variant ids).
const WebPEncodingEffort = 0

// EncodedImage is one ladder output.
type EncodedImage struct {
	Data      []byte
	MediaType attachment.ImageMediaType
	Width     int
	Height    int
}

// EncodingLadder builds the lazy candidates for one prepared raster.
func EncodingLadder(prepared *image.NRGBA, hasAlpha bool) []func() (EncodedImage, error) {
	w, h := prepared.Rect.Dx(), prepared.Rect.Dy()
	if hasAlpha {
		webpLadder := make([]func() (EncodedImage, error), 0, len(ImageEncodingQualities))
		for _, quality := range ImageEncodingQualities {
			quality := quality
			webpLadder = append(webpLadder, func() (EncodedImage, error) {
				data, err := encodeWebPLossy(prepared, quality)
				if errors.Is(err, errWebPLossyTooLarge) {
					// The frame's mode data does not fit the VP8 first
					// partition; the lossless writer has no such limit.
					data, err = encodeWebPLossless(prepared)
				}
				if err != nil {
					return EncodedImage{}, err
				}
				return EncodedImage{data, attachment.MediaWebP, w, h}, nil
			})
		}
		return webpLadder
	}
	opaque := flattenOpaque(prepared)
	ladder := make([]func() (EncodedImage, error), 0, len(ImageEncodingQualities))
	for _, quality := range ImageEncodingQualities {
		ladder = append(ladder, func() (EncodedImage, error) {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, opaque, &jpeg.Options{Quality: quality}); err != nil {
				return EncodedImage{}, err
			}
			return EncodedImage{buf.Bytes(), attachment.MediaJPEG, w, h}, nil
		})
	}
	return ladder
}

// EncodeFirstWithinLimit runs candidates in order and stops at the first
// fitting output; exhausted reports that none fit and the smallest is returned.
func EncodeFirstWithinLimit(attempts []func() (EncodedImage, error), targetBytes int) (result EncodedImage, exhausted bool, err error) {
	if len(attempts) == 0 {
		return EncodedImage{}, false, errors.New("image encoding requires at least one candidate")
	}
	smallest, err := attempts[0]()
	if err != nil {
		return EncodedImage{}, false, err
	}
	if len(smallest.Data) <= targetBytes {
		return smallest, false, nil
	}
	for _, attempt := range attempts[1:] {
		candidate, err := attempt()
		if err != nil {
			return EncodedImage{}, false, err
		}
		if len(candidate.Data) <= targetBytes {
			return candidate, false, nil
		}
		if len(candidate.Data) < len(smallest.Data) {
			smallest = candidate
		}
	}
	return smallest, true, nil
}
