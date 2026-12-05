// Port of DSH packages/attachment/attachment/src/types.ts.
//
// Durable attachment vocabulary. JSON field order follows the object DSH
// builds (these references are written into session logs).

package attachment

import (
	"context"
	"encoding/json"
	"io"
)

// ImageMediaType is a raster image format accepted by the version-one path.
type ImageMediaType string

// Accepted image media types.
const (
	MediaPNG  ImageMediaType = "image/png"
	MediaJPEG ImageMediaType = "image/jpeg"
	MediaWebP ImageMediaType = "image/webp"
	MediaGIF  ImageMediaType = "image/gif"
)

// Dimensions are integer width and height in pixels.
type Dimensions struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// ImageAttachmentRef is the durable, serializable reference to one immutable
// normalized image.
type ImageAttachmentRef struct {
	// AttachmentID is the opaque storage identifier; never a path or URL.
	AttachmentID AttachmentID `json:"attachmentId"`
	// MediaType is verified from the stored bytes.
	MediaType ImageMediaType `json:"mediaType"`
	// Width is the intrinsic encoded width in pixels.
	Width int `json:"width"`
	// Height is the intrinsic encoded height in pixels.
	Height int `json:"height"`
	// Bytes is the exact encoded byte length.
	Bytes int `json:"bytes"`
	// Name is the optional display name stripped of local path information.
	Name *string `json:"name,omitempty"`
	// OriginalDimensions are the orientation-applied input dimensions before
	// normalization scaling; present only when normalization reduced the image.
	OriginalDimensions *Dimensions `json:"originalDimensions,omitempty"`
}

// FileAttachmentRef is the durable, serializable reference to one verbatim
// stored file; AttachmentID is the sha256 digest of exactly those bytes.
type FileAttachmentRef struct {
	AttachmentID AttachmentID `json:"attachmentId"`
	// Name is the sanitized display filename, also the stored leaf name.
	Name string `json:"name"`
	// Bytes is the exact byte length.
	Bytes int `json:"bytes"`
}

// EncodedFileAttachment is a base64-encoded file upload.
type EncodedFileAttachment struct {
	// Data is the canonical base64 encoding of the file bytes.
	Data string `json:"data"`
	// Name is the optional display name; never interpreted as a path.
	Name *string `json:"name,omitempty"`
}

// SaveFileAttachment is a request to durably commit one file verbatim.
type SaveFileAttachment struct {
	Data []byte
	Name *string
}

// SaveFileStreamAttachment is a request to durably commit one file from
// bounded byte chunks; providers must not retain the complete sequence.
type SaveFileStreamAttachment struct {
	// Data yields the exact file bytes in order.
	Data io.Reader
	// Signal is optional cancellation for source reads and storage writes.
	Signal context.Context
	Name   *string
}

// ImageAttachmentLimits are the deployment-resolved limits used by upload
// admission and request buffering.
type ImageAttachmentLimits struct {
	MaxImageBytes        int              `json:"maxImageBytes"`
	MaxImagesPerMessage  int              `json:"maxImagesPerMessage"`
	MaxMessageImageBytes int              `json:"maxMessageImageBytes"`
	MaxImagePixels       int              `json:"maxImagePixels"`
	MaxImageDimension    int              `json:"maxImageDimension"`
	MediaTypes           []ImageMediaType `json:"mediaTypes"`
}

// EncodedImageAttachment is a base64-encoded image upload.
type EncodedImageAttachment struct {
	// MediaType is declared, verified against the decoded bytes.
	MediaType ImageMediaType `json:"mediaType"`
	// Data is the canonical base64 encoding of the image bytes.
	Data string  `json:"data"`
	Name *string `json:"name,omitempty"`
}

// Admission part types.
const (
	PartText  = "text"
	PartImage = "image"
	PartFile  = "file"
)

// AttachmentAdmissionPart is one Host prompt part whose upload receipts are
// resolved: text (Text); an encoded image (MediaType, Data, Name); a stored
// image (Image + EncodedBytes); or a stored file (File). PromptContentPart is
// the text / encoded-image subset accepted from the browser.
type AttachmentAdmissionPart struct {
	Type string
	Text string
	// Encoded image fields.
	MediaType ImageMediaType
	Data      string
	Name      *string
	// Image is a stored image reference; EncodedBytes is its upload length.
	Image        *ImageAttachmentRef
	EncodedBytes int
	// File is a stored file reference.
	File *FileAttachmentRef
}

// PromptContentPart is browser-submitted prompt content (text or encoded image).
type PromptContentPart = AttachmentAdmissionPart

// AdmittedPromptContentPart is Host-admitted prompt content with every
// attachment represented by its durable reference.
type AdmittedPromptContentPart struct {
	Type string
	Text string
	// Image is set for `image`, File for `file`.
	Image *ImageAttachmentRef
	File  *FileAttachmentRef
}

// MarshalJSON renders `{type, text}` or `{type, attachment}`.
func (p AdmittedPromptContentPart) MarshalJSON() ([]byte, error) {
	switch p.Type {
	case PartText:
		return json.Marshal(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{p.Type, p.Text})
	case PartImage:
		return json.Marshal(struct {
			Type       string              `json:"type"`
			Attachment *ImageAttachmentRef `json:"attachment"`
		}{p.Type, p.Image})
	}
	return json.Marshal(struct {
		Type       string             `json:"type"`
		Attachment *FileAttachmentRef `json:"attachment"`
	}{p.Type, p.File})
}

// SaveImageAttachment is a request to validate and durably commit one image.
type SaveImageAttachment struct {
	Data []byte
	// MediaType is caller-declared, checked against fully decoded bytes.
	MediaType ImageMediaType
	Name      *string
}

// StoredImageAttachment is stored image bytes returned after reference and
// digest verification.
type StoredImageAttachment struct {
	Ref  ImageAttachmentRef
	Data []byte
}

// ImageRequestTarget is the deterministic request-image target selected by
// one exact model route for one attachment.
type ImageRequestTarget struct {
	Width            int `json:"width"`
	Height           int `json:"height"`
	MaxImageBytes    int `json:"maxImageBytes"`
	ImageTargetBytes int `json:"imageTargetBytes"`
}

// RequestImageAttachment is the cached request version derived from one
// normalized attachment.
type RequestImageAttachment struct {
	VariantID  ImageVariantID
	Attachment ImageAttachmentRef
	Data       []byte
	MediaType  ImageMediaType
	Bytes      int
	Width      int
	Height     int
	// Depth is always `uchar`, Space always `srgb`.
	Depth    string
	Space    string
	HasAlpha bool
}
