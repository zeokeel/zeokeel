// Port of DSH packages/attachment/attachment/src/error.ts.

package attachment

import (
	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
)

// AttachmentErrorCode is a stable attachment failure code.
type AttachmentErrorCode = string

var imageAdmissionErrorCodes = []string{
	"TOO_MANY_IMAGES",
	"IMAGES_TOO_LARGE",
	"UNSUPPORTED_IMAGE_TYPE",
	"INVALID_IMAGE_BASE64",
	"INVALID_IMAGE",
	"IMAGE_TYPE_MISMATCH",
	"IMAGE_TOO_LARGE",
	"IMAGE_TOO_MANY_PIXELS",
	"IMAGE_DIMENSION_TOO_LARGE",
}

var attachmentErrorCodes = append(append([]string{}, imageAdmissionErrorCodes...),
	"INVALID_FILE_BASE64",
	"INVALID_ATTACHMENT_REF",
	"ATTACHMENT_CORRUPT",
	"ATTACHMENT_WRITE_FAILED",
	"ATTACHMENT_NOT_FOUND",
	"ATTACHMENT_READ_FAILED",
	"ATTACHMENT_PROJECTION_UNSUPPORTED",
	"IMAGE_REQUEST_TOO_LARGE",
	"ATTACHMENT_FILES_UNSUPPORTED",
)

func setOf(codes []string) map[string]bool {
	out := make(map[string]bool, len(codes))
	for _, code := range codes {
		out[code] = true
	}
	return out
}

var (
	imageAdmissionErrorCodeSet = setOf(imageAdmissionErrorCodes)
	attachmentErrorCodeSet     = setOf(attachmentErrorCodes)
)

// NewPromptContentError reports prompt content outside the vocabulary the
// prompt accepts (an unknown part type, or an image part with nothing admitted
// for it).
//
// It carries no attachment code: DSH's prompt vocabulary is enforced by the
// gateway parameter's strict codec, which reports `gateway/arguments-invalid`,
// and DSH never emits an attachment-level code for it. Registering one here
// would make CodeOf recognise a value no DSH host can produce.
func NewPromptContentError(message string) *AttachmentError {
	return NewAttachmentError(message, "", nil)
}

// AttachmentError is a stable failure suitable for host RPC error mapping;
// it is a HarnessError named `AttachmentError`.
type AttachmentError struct {
	*harnesserror.HarnessError
}

// NewAttachmentError builds an AttachmentError; cause may be nil.
func NewAttachmentError(message string, code AttachmentErrorCode, cause error) *AttachmentError {
	return &AttachmentError{harnesserror.Named("AttachmentError", message, code, cause)}
}

// IsAttachmentError identifies attachment failures by their stable code
// (across duplicate implementations, like DSH's code-set match).
func IsAttachmentError(err error) bool {
	code, ok := harnesserror.CodeOf(err)
	return ok && attachmentErrorCodeSet[code]
}

// IsImageAdmissionError distinguishes caller-correctable image admission
// failures from storage faults.
func IsImageAdmissionError(err error) bool {
	code, ok := harnesserror.CodeOf(err)
	return ok && imageAdmissionErrorCodeSet[code]
}

// CodeOf returns an attachment error's code ("" when err is not one).
func CodeOf(err error) string {
	code, ok := harnesserror.CodeOf(err)
	if !ok || !attachmentErrorCodeSet[code] {
		return ""
	}
	return code
}
