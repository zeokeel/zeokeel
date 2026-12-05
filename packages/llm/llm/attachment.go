// The dsh-attachment types dsh-llm's public surface names (DSH
// packages/attachment/attachment/src/types.ts: ImageAttachmentRef,
// FileAttachmentRef, ImageRequestTarget, RequestImageAttachment,
// ImageMediaType), aliased from packages/attachment/attachment, plus the
// structural service faces dsh-llm consumes.

package llm

import "github.com/zeokeel/zeokeel/packages/attachment/attachment"

// AttachmentID is an opaque storage identifier (`sha256:<hex>`); never a
// filesystem path or bearer URL.
type AttachmentID = attachment.AttachmentID

// ImageVariantID keys one cached request version of an image.
type ImageVariantID = attachment.ImageVariantID

// ImageMediaType is a raster image format accepted by the attachment path.
type ImageMediaType = attachment.ImageMediaType

// Accepted image media types.
const (
	ImagePNG  = attachment.MediaPNG
	ImageJPEG = attachment.MediaJPEG
	ImageWebP = attachment.MediaWebP
	ImageGIF  = attachment.MediaGIF
)

// ImageDimensions are pixel dimensions.
type ImageDimensions = attachment.Dimensions

// ImageAttachmentRef is a durable, serializable reference to one immutable
// normalized image.
type ImageAttachmentRef = attachment.ImageAttachmentRef

// FileAttachmentRef is a durable, serializable reference to one verbatim
// stored file.
type FileAttachmentRef = attachment.FileAttachmentRef

// ImageRequestTarget is the maximum request projection of one image.
type ImageRequestTarget = attachment.ImageRequestTarget

// RequestImageAttachment is a cached request version derived from one
// normalized attachment.
type RequestImageAttachment = attachment.RequestImageAttachment

// AttachmentHostPaths is the structural face of the `attachments` service
// dsh-llm consumes (DSH `ctx.get('attachments')?.fileHostPath`).
type AttachmentHostPaths interface {
	ImageHostPath(ref ImageAttachmentRef) (string, bool, error)
	FileHostPath(ref FileAttachmentRef) (string, bool, error)
}

// ProcessPathMapper is the structural face of the `fs` service dsh-llm
// consumes (DSH `processPathFromHostPath`).
type ProcessPathMapper interface {
	ProcessPathFromHostPath(hostPath string) (string, bool)
}
