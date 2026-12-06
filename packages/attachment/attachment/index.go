// Port of DSH packages/attachment/attachment/src/index.ts.
//
// Durable attachment storage seam (`ctx.attachments`). DSH's abstract
// AttachmentStore class becomes the AttachmentStore interface; its concrete
// base methods are the package functions SaveImagesDefault,
// AdmitPromptContent and AdmitEncodedFile, and Unsupported supplies the
// default rejections of the optional members.

package attachment

import (
	"context"
	"fmt"
	"io"
	"slices"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// ServiceName is the Cordis service name.
const ServiceName = "attachments"

// Key is the `attachments` service.
var Key = cordis.NewServiceKey[AttachmentStore](ServiceName)

// AttachmentStore is the immutable binary attachment service.
// Implementations validate bytes before publishing a reference.
type AttachmentStore interface {
	// ImageLimits is the deployment-resolved image policy.
	ImageLimits() ImageAttachmentLimits
	// ValidateImage validates one image without persisting it.
	ValidateImage(input SaveImageAttachment) error
	// SaveImages validates and durably commits one ordered image batch
	// (SaveImagesDefault is the DSH base behavior).
	SaveImages(inputs []SaveImageAttachment) ([]ImageAttachmentRef, error)
	// SaveImage validates and durably commits one image.
	SaveImage(input SaveImageAttachment) (ImageAttachmentRef, error)
	// ReadImage reads one image and verifies it against ref.
	ReadImage(ctx context.Context, ref ImageAttachmentRef) (StoredImageAttachment, error)
	// ImageHostPath locates the normalized object on the host filesystem;
	// ok false when this backend is not host-file-backed.
	ImageHostPath(ref ImageAttachmentRef) (path string, ok bool, err error)
	// SaveFile durably commits one file byte-for-byte.
	SaveFile(input SaveFileAttachment) (FileAttachmentRef, error)
	// SaveFileStream durably commits one file from bounded chunks.
	SaveFileStream(input SaveFileStreamAttachment) (FileAttachmentRef, error)
	// ReadFileStream reads and verifies one verbatim stored file as a
	// stream; integrity failures surface as a read error at the end.
	ReadFileStream(ctx context.Context, ref FileAttachmentRef) (io.ReadCloser, error)
	// FileHostPath locates the verbatim stored file on the host filesystem.
	FileHostPath(ref FileAttachmentRef) (path string, ok bool, err error)
	// ReadImageRequest generates or reads one deterministic model-request
	// version of the stored normalized image.
	ReadImageRequest(ctx context.Context, ref ImageAttachmentRef, target ImageRequestTarget) (RequestImageAttachment, error)
}

// Unsupported supplies DSH's default rejections for the optional members;
// embed it in a backend without verbatim files or request projection.
type Unsupported struct{}

// ImageHostPath implements AttachmentStore: not host-file-backed.
func (Unsupported) ImageHostPath(ImageAttachmentRef) (string, bool, error) { return "", false, nil }

// FileHostPath implements AttachmentStore: not host-file-backed.
func (Unsupported) FileHostPath(FileAttachmentRef) (string, bool, error) { return "", false, nil }

// SaveFile implements AttachmentStore: rejected.
func (Unsupported) SaveFile(SaveFileAttachment) (FileAttachmentRef, error) {
	return FileAttachmentRef{}, NewAttachmentError("The mounted attachment provider cannot store verbatim files.", "ATTACHMENT_FILES_UNSUPPORTED", nil)
}

// SaveFileStream implements AttachmentStore: rejected.
func (Unsupported) SaveFileStream(SaveFileStreamAttachment) (FileAttachmentRef, error) {
	return FileAttachmentRef{}, NewAttachmentError("The mounted attachment provider cannot stream verbatim files.", "ATTACHMENT_FILES_UNSUPPORTED", nil)
}

// ReadFileStream implements AttachmentStore: rejected.
func (Unsupported) ReadFileStream(ctx context.Context, _ FileAttachmentRef) (io.ReadCloser, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return nil, NewAttachmentError("The mounted attachment provider cannot read verbatim files.", "ATTACHMENT_FILES_UNSUPPORTED", nil)
}

// ReadImageRequest implements AttachmentStore: rejected.
func (Unsupported) ReadImageRequest(ctx context.Context, _ ImageAttachmentRef, _ ImageRequestTarget) (RequestImageAttachment, error) {
	if ctx != nil && ctx.Err() != nil {
		return RequestImageAttachment{}, context.Cause(ctx)
	}
	return RequestImageAttachment{}, NewAttachmentError("The mounted attachment provider cannot derive model-request images.", "ATTACHMENT_PROJECTION_UNSUPPORTED", nil)
}

// assertMessageImages refuses one message whose images exceed the
// configured count or aggregate byte limit.
func assertMessageImages(limits ImageAttachmentLimits, count, bytes int) error {
	if count > limits.MaxImagesPerMessage {
		return NewAttachmentError("Image batch exceeds the configured image-count limit.", "TOO_MANY_IMAGES", nil)
	}
	if bytes > limits.MaxMessageImageBytes {
		return NewAttachmentError("Image batch exceeds the configured aggregate image-byte limit.", "IMAGES_TOO_LARGE", nil)
	}
	return nil
}

// ValidateImageBatch validates one ordered image batch's count, aggregate
// bytes and media types before committing any member.
func ValidateImageBatch(limits ImageAttachmentLimits, inputs []SaveImageAttachment) error {
	total := 0
	for _, input := range inputs {
		total += len(input.Data)
	}
	if err := assertMessageImages(limits, len(inputs), total); err != nil {
		return err
	}
	for _, input := range inputs {
		if !slices.Contains(limits.MediaTypes, input.MediaType) {
			return NewAttachmentError(fmt.Sprintf("Image type %s is not accepted by this deployment.", input.MediaType), "UNSUPPORTED_IMAGE_TYPE", nil)
		}
	}
	return nil
}

// SaveImagesDefault is DSH's base AttachmentStore.saveImages: validate the
// batch, validate every member, then save each in order.
func SaveImagesDefault(store AttachmentStore, inputs []SaveImageAttachment) ([]ImageAttachmentRef, error) {
	if err := ValidateImageBatch(store.ImageLimits(), inputs); err != nil {
		return nil, err
	}
	for _, input := range inputs {
		if err := store.ValidateImage(input); err != nil {
			return nil, err
		}
	}
	refs := make([]ImageAttachmentRef, 0, len(inputs))
	for _, input := range inputs {
		ref, err := store.SaveImage(input)
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// base64ByteLength is Node's Buffer.byteLength(data, 'base64').
func base64ByteLength(data string) int {
	n := len(data)
	if n > 0 && data[n-1] == '=' {
		n--
		if n > 0 && data[n-1] == '=' {
			n--
		}
	}
	return n * 3 >> 2
}

// AdmitPromptContent admits one Host prompt and replaces each encoded image
// with its durable reference. Text, durable file references, and already
// stored images pass through unchanged. Every image part counts toward the
// count and aggregate byte limits; refused content starts no writes.
func AdmitPromptContent(store AttachmentStore, content []AttachmentAdmissionPart) ([]AdmittedPromptContentPart, error) {
	var encoded []EncodedImageAttachment
	storedCount, storedBytes, encodedBytes := 0, 0, 0
	for _, part := range content {
		if part.Type != PartImage {
			continue
		}
		if part.Image != nil {
			storedCount++
			storedBytes += part.EncodedBytes
			continue
		}
		encoded = append(encoded, EncodedImageAttachment{MediaType: part.MediaType, Data: part.Data, Name: part.Name})
		encodedBytes += base64ByteLength(part.Data)
	}
	// Each upload passed the limits alone; the encoded batch checks only itself.
	if storedCount > 0 {
		if err := assertMessageImages(store.ImageLimits(), len(encoded)+storedCount, encodedBytes+storedBytes); err != nil {
			return nil, err
		}
	}
	var refs []ImageAttachmentRef
	if len(encoded) > 0 {
		var err error
		if refs, err = AdmitEncodedImages(store, encoded); err != nil {
			return nil, err
		}
	}
	out := make([]AdmittedPromptContentPart, 0, len(content))
	next := 0
	for _, part := range content {
		switch {
		case part.Type == PartText:
			out = append(out, AdmittedPromptContentPart{Type: PartText, Text: part.Text})
		case part.Type == PartFile:
			out = append(out, AdmittedPromptContentPart{Type: PartFile, File: part.File})
		case part.Image != nil:
			out = append(out, AdmittedPromptContentPart{Type: PartImage, Image: part.Image})
		case part.Type == PartImage:
			// An image part without a stored reference is one of the uploads
			// admitted above; the two lists are built in the same order.
			if next >= len(refs) {
				return nil, NewPromptContentError(fmt.Sprintf("image part %d has no admitted attachment", next))
			}
			ref := refs[next]
			next++
			out = append(out, AdmittedPromptContentPart{Type: PartImage, Image: &ref})
		default:
			// Any other `type` is not part of the prompt vocabulary. Falling
			// through to the image branch indexed an empty slice and panicked,
			// which surfaced as a server-side internal error for what is bad
			// client input.
			return nil, NewPromptContentError(fmt.Sprintf("unknown prompt content type %q", part.Type))
		}
	}
	return out, nil
}
