// Port of DSH packages/attachment/attachment-local/src/request-image.ts.
//
// Deterministic cached image versions for model requests, cached under
// `<cache>/request-images/<aa>/<variant sha256>`. Variant ids hash the exact
// DSH descriptor JSON, so both products address the same cache entries.

package attachmentlocal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
)

// RequestImageTransformVersion is included in every cache identity.
const RequestImageTransformVersion = "request-image-v7"

// RequestImageResizePolicy is the resolved size-reduction controls.
type RequestImageResizePolicy struct {
	MinShrinkFactor float64
	ByteHeadroom    float64
}

func checkedInteger(value int, name string) error {
	if value <= 0 || value > 1<<53-1 {
		return attachment.NewAttachmentError(name+" must be a positive integer.", "INVALID_ATTACHMENT_REF", nil)
	}
	return nil
}

func validateTarget(t attachment.ImageRequestTarget) error {
	for _, c := range []struct {
		v int
		n string
	}{{t.Width, "Image request width"}, {t.Height, "Image request height"}, {t.MaxImageBytes, "Image request maxImageBytes"}, {t.ImageTargetBytes, "Image request imageTargetBytes"}} {
		if err := checkedInteger(c.v, c.n); err != nil {
			return err
		}
	}
	if t.ImageTargetBytes > t.MaxImageBytes {
		return attachment.NewAttachmentError("Image request imageTargetBytes must not exceed maxImageBytes.", "INVALID_ATTACHMENT_REF", nil)
	}
	return nil
}

func jsNumber(v float64) string { return storage.FormatNumber(v) }

func descriptor(ref attachment.ImageAttachmentRef, t attachment.ImageRequestTarget, p RequestImageResizePolicy) string {
	id, _ := json.Marshal(string(ref.AttachmentID))
	q := "[85,75,60]"
	return `{"transformVersion":"` + RequestImageTransformVersion + `","attachmentId":` + string(id) +
		`,"targetWidth":` + strconv.Itoa(t.Width) + `,"targetHeight":` + strconv.Itoa(t.Height) +
		`,"maxImageBytes":` + strconv.Itoa(t.MaxImageBytes) + `,"imageTargetBytes":` + strconv.Itoa(t.ImageTargetBytes) +
		`,"resize":{"minShrinkFactor":` + jsNumber(p.MinShrinkFactor) + `,"byteHeadroom":` + jsNumber(p.ByteHeadroom) + `}` +
		`,"encoding":{"webpQualities":` + q + `,"webpEffort":` + strconv.Itoa(WebPEncodingEffort) + `,"jpegQualities":` + q +
		`,"order":["alpha:webp","opaque:jpeg"],"colourspace":"srgb"}}`
}

// RequestImageVariantID is the deterministic identity of one request version.
func RequestImageVariantID(ref attachment.ImageAttachmentRef, t attachment.ImageRequestTarget, p RequestImageResizePolicy) attachment.ImageVariantID {
	return attachment.ImageVariantID("sha256:" + digest([]byte(descriptor(ref, t, p))))
}

func requestRaster(stored attachment.StoredImageAttachment, size attachment.Dimensions) (*image.NRGBA, error) {
	decoded, err := decodeRaster(stored.Data, stored.Ref.MediaType)
	if err != nil {
		return nil, err
	}
	raster := toNRGBA(decoded)
	sw, sh := raster.Rect.Dx(), raster.Rect.Dy()
	var w, h int
	if stored.Ref.Width >= stored.Ref.Height {
		w = min(size.Width, sw)
		h = max(1, int(math.Round(float64(sh)*float64(w)/float64(sw))))
	} else {
		h = min(size.Height, sh)
		w = max(1, int(math.Round(float64(sw)*float64(h)/float64(sh))))
	}
	return resize(raster, w, h), nil
}

// encodeRequestCandidate runs one request-image ladder. It is a variable so the
// abort test can inject cancellation between two encodings, mirroring DSH's
// `vi.spyOn(encoding, 'encodeFirstWithinLimit')`.
var encodeRequestCandidate = EncodeFirstWithinLimit

func createRequestImage(ctx context.Context, stored attachment.StoredImageAttachment, t attachment.ImageRequestTarget, hasAlpha bool, p RequestImageResizePolicy) (EncodedImage, error) {
	src := stored.Ref
	if t.Width >= src.Width && t.Height >= src.Height && len(stored.Data) <= t.ImageTargetBytes {
		return EncodedImage{stored.Data, src.MediaType, src.Width, src.Height}, nil
	}
	edge := t.Height
	if src.Width >= src.Height {
		edge = t.Width
	}
	dims := attachment.LongEdgeDimensions(src.Width, src.Height, edge)
	if dims.Width > t.Width || dims.Height > t.Height {
		dims = attachment.RequestImageDimensions(src.Width, src.Height, math.Inf(1), float64(t.Width), float64(t.Height))
	}
	for {
		if err := ctxErr(ctx); err != nil {
			return EncodedImage{}, err
		}
		raster, err := requestRaster(stored, dims)
		if err != nil {
			return EncodedImage{}, err
		}
		candidate, _, err := encodeRequestCandidate(EncodingLadder(raster, hasAlpha), t.ImageTargetBytes)
		if err != nil {
			return EncodedImage{}, err
		}
		if err := ctxErr(ctx); err != nil {
			return EncodedImage{}, err
		}
		if len(candidate.Data) <= t.MaxImageBytes {
			return candidate, nil
		}
		longEdge := max(candidate.Width, candidate.Height)
		if longEdge == 1 {
			return EncodedImage{}, attachment.NewAttachmentError(fmt.Sprintf("Image still exceeds the %d-byte request limit at 1x1 pixels. Increase the image byte limit.", t.MaxImageBytes), "IMAGE_REQUEST_TOO_LARGE", nil)
		}
		divisor := math.Max(p.MinShrinkFactor, math.Sqrt(float64(len(candidate.Data))/(p.ByteHeadroom*float64(t.MaxImageBytes))))
		next := max(1, min(longEdge-1, int(math.Floor(float64(longEdge)/divisor))))
		dims = attachment.LongEdgeDimensions(src.Width, src.Height, next)
	}
}

func cachePath(root, hash string) string {
	return filepath.Join(root, "request-images", hash[:2], hash)
}

type verifiedRequestImage struct {
	EncodedImage
	hasAlpha bool
}

func readCached(path string, t attachment.ImageRequestTarget, expectedAlpha bool) *verifiedRequestImage {
	data, err := os.ReadFile(path)
	if err != nil || len(data) > t.MaxImageBytes {
		return nil
	}
	d, err := ProbeImage(data)
	if err != nil || d.Depth != "uchar" || d.Space != "srgb" || d.Width > t.Width || d.Height > t.Height || !encodedAlphaIsCompatible(&expectedAlpha, d) {
		return nil
	}
	return &verifiedRequestImage{EncodedImage{data, d.MediaType, d.Width, d.Height}, d.HasAlpha}
}

func verifyRequestImage(img EncodedImage, expectedAlpha bool) (verifiedRequestImage, error) {
	d, err := DetectImage(img.Data, DecodedImageLimits{})
	if err != nil || d.Depth != "uchar" || d.Space != "srgb" || d.Width != img.Width || d.Height != img.Height ||
		d.MediaType != img.MediaType || !encodedAlphaIsCompatible(&expectedAlpha, d) {
		return verifiedRequestImage{}, attachment.NewAttachmentError("Encoded model-request image does not match its verified 8-bit sRGB metadata.", "ATTACHMENT_WRITE_FAILED", nil)
	}
	return verifiedRequestImage{img, d.HasAlpha}, nil
}

func writeCached(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary := path + "." + randomUUID() + ".tmp"
	defer os.Remove(temporary)
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// ReadRequestImageFile generates or reuses one request image below the
// attachment cache root.
func ReadRequestImageFile(ctx context.Context, root string, stored attachment.StoredImageAttachment, t attachment.ImageRequestTarget, p RequestImageResizePolicy) (attachment.RequestImageAttachment, error) {
	if err := ctxErr(ctx); err != nil {
		return attachment.RequestImageAttachment{}, err
	}
	if err := validateTarget(t); err != nil {
		return attachment.RequestImageAttachment{}, err
	}
	source, err := ProbeImage(stored.Data)
	if err != nil {
		return attachment.RequestImageAttachment{}, err
	}
	variantID := RequestImageVariantID(stored.Ref, t, p)
	path := cachePath(root, string(variantID)[len("sha256:"):])
	version := readCached(path, t, source.HasAlpha)
	if version == nil {
		created, err := createRequestImage(ctx, stored, t, source.HasAlpha, p)
		if err != nil {
			var attachmentErr *attachment.AttachmentError
			if ctxErr(ctx) == nil && !errors.As(err, &attachmentErr) {
				err = attachment.NewAttachmentError("Unable to derive the model-request image.", "ATTACHMENT_WRITE_FAILED", err)
			}
			return attachment.RequestImageAttachment{}, err
		}
		passthrough := len(created.Data) == len(stored.Data) && len(stored.Data) > 0 && &created.Data[0] == &stored.Data[0]
		if passthrough {
			version = &verifiedRequestImage{created, source.HasAlpha}
		} else {
			verified, err := verifyRequestImage(created, source.HasAlpha)
			if err != nil {
				return attachment.RequestImageAttachment{}, err
			}
			version = &verified
		}
		if err := ctxErr(ctx); err != nil {
			return attachment.RequestImageAttachment{}, err
		}
		if !passthrough {
			if err := writeCached(path, version.Data); err != nil && !errors.Is(err, fs.ErrExist) {
				return attachment.RequestImageAttachment{}, attachment.NewAttachmentError("Unable to persist attachment.", "ATTACHMENT_WRITE_FAILED", err)
			}
		}
	}
	return attachment.RequestImageAttachment{
		VariantID: variantID, Attachment: stored.Ref, Data: version.Data, MediaType: version.MediaType,
		Bytes: len(version.Data), Width: version.Width, Height: version.Height, Depth: "uchar", Space: "srgb", HasAlpha: version.hasAlpha,
	}, nil
}
