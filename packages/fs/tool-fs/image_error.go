// Port of DSH packages/fs/tool-fs/src/image-error.ts.
//
// Typed `read_image` failures.

package toolfs

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// IMAGE_INPUT_ERROR_CODES are every `read_image` failure the tool classifies
// itself, before the attachment store sees the bytes:
//
//   - MODEL_DOES_NOT_SUPPORT_IMAGES: the calling route does not declare image
//     input; switch to an image-capable model.
//   - IMAGE_UNSUPPORTED_FORMAT: the extension, the file signature, or the
//     deployment's accepted media types exclude the format.
//
// Failures the attachment store classifies keep their AttachmentError codes.
var IMAGE_INPUT_ERROR_CODES = []string{
	"MODEL_DOES_NOT_SUPPORT_IMAGES",
	"IMAGE_UNSUPPORTED_FORMAT",
}

// ImageInputErrorCode is one `read_image` failure code.
type ImageInputErrorCode = string

// ImageInputError is the typed `read_image` failure (name `ImageInputError`).
type ImageInputError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError.
func (e *ImageInputError) Unwrap() error { return e.HarnessError }

// NewImageInputError builds an ImageInputError; cause may be nil.
func NewImageInputError(message string, code ImageInputErrorCode, cause error) *ImageInputError {
	return &ImageInputError{dsherror.Named("ImageInputError", message, code, cause)}
}
