// Port of DSH packages/client/file-upload/src/types.ts (Host-relevant part;
// the browser fetch carrier types are not ported).

package fileupload

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// FileUploadReceiptID is Host-minted authority for one staged upload in one
// Agent scope.
type FileUploadReceiptID string

// EncodedFileUploadRequest is the canonical encoded upload accepted by the
// Remote fallback.
type EncodedFileUploadRequest struct {
	// Data is the canonical base64 encoding of the exact file bytes.
	Data string `json:"data"`
	// Name is the optional display name; the Host sanitizes it.
	Name *string `json:"name,omitempty"`
}

// FileUploadValue is the durable receipt for one staged file upload.
type FileUploadValue struct {
	ReceiptID FileUploadReceiptID          `json:"receiptId"`
	File      attachment.FileAttachmentRef `json:"file"`
}

// ImageUploadValue is the durable receipt for one staged image upload.
type ImageUploadValue struct {
	ReceiptID FileUploadReceiptID           `json:"receiptId"`
	Image     attachment.ImageAttachmentRef `json:"image"`
}

// Staged attachment kinds.
const (
	StagedFile  = "file"
	StagedImage = "image"
)

// StagedAttachment is the durable attachment one receipt names: a verbatim
// file, or a normalized prompt image with the byte length of its upload.
type StagedAttachment struct {
	Type         string
	File         *attachment.FileAttachmentRef
	Image        *attachment.ImageAttachmentRef
	EncodedBytes int
}

// MarshalJSON renders DSH's `{type, attachment[, encodedBytes]}` union.
func (s StagedAttachment) MarshalJSON() ([]byte, error) {
	if s.Type == StagedImage {
		return json.Marshal(struct {
			Type         string                         `json:"type"`
			Attachment   *attachment.ImageAttachmentRef `json:"attachment"`
			EncodedBytes int                            `json:"encodedBytes"`
		}{s.Type, s.Image, s.EncodedBytes})
	}
	return json.Marshal(struct {
		Type       string                        `json:"type"`
		Attachment *attachment.FileAttachmentRef `json:"attachment"`
	}{s.Type, s.File})
}
