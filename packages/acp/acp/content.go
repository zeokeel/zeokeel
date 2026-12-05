// Port of DSH packages/acp/acp/src/content.ts.
//
// ACP wire-content admission and projection owned by the ACP adapter.

package acp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// imageMediaTypes are the raster formats shared by ACP image blocks and the core
// attachment vocabulary.
var imageMediaTypes = []string{"image/png", "image/jpeg", "image/webp", "image/gif"}

// canonicalBase64 is RFC 4648 base64 without whitespace or URL-safe aliases.
var canonicalBase64 = regexp.MustCompile(`^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$`)

// AcpContentFailureKind is the content-admission failure category used by the
// protocol handler.
type AcpContentFailureKind = string

// Content failure kinds.
const (
	ContentInvalid  AcpContentFailureKind = "invalid"
	ContentInternal AcpContentFailureKind = "internal"
)

// AcpContentError is an error with a stable ACP request-failure category and no
// raw binary payload.
type AcpContentError struct {
	// Message is the safe protocol-facing detail without inline binary data.
	Message string
	// Kind is the request-failure category.
	Kind AcpContentFailureKind
	// Cause is the optional causal error.
	Cause error
}

// Error implements error.
func (e *AcpContentError) Error() string { return e.Message }

// Unwrap exposes the cause chain.
func (e *AcpContentError) Unwrap() error { return e.Cause }

// ACPContentBlock is one ACP prompt content block (`ContentBlock` in the ACP
// schema). Only the variants this bridge accepts keep typed fields.
type ACPContentBlock struct {
	// Type is `text`, `resource_link`, `image`, `audio`, or `resource`.
	Type string `json:"type"`
	// Text is the text block's content.
	Text string `json:"text,omitempty"`
	// Name and URI are the resource link's display name and target.
	Name string `json:"name,omitempty"`
	URI  string `json:"uri,omitempty"`
	// Data is the inline image's canonical base64 payload.
	Data string `json:"data,omitempty"`
	// MimeType is the inline image's declared media type.
	MimeType string `json:"mimeType,omitempty"`
}

// ACPTextContent is ACP text content (`ContentChunk.content` for text).
type ACPTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ACPImageContent is ACP image content.
type ACPImageContent struct {
	Type     string `json:"type"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

// imageMediaType narrows a wire MIME string to the durable raster vocabulary.
func imageMediaType(value string) (string, bool) {
	for _, mediaType := range imageMediaTypes {
		if value == mediaType {
			return mediaType, true
		}
	}
	return "", false
}

// decodeImage strictly decodes one ACP inline image without accepting base64
// aliases.
func decodeImage(block ACPContentBlock) (attachment.SaveImageAttachment, error) {
	mediaType, ok := imageMediaType(block.MimeType)
	if !ok {
		return attachment.SaveImageAttachment{}, &AcpContentError{
			Message: "image mimeType must be image/png, image/jpeg, image/webp, or image/gif",
			Kind:    ContentInvalid,
		}
	}
	if !canonicalBase64.MatchString(block.Data) {
		return attachment.SaveImageAttachment{}, &AcpContentError{
			Message: "image data must be canonical base64", Kind: ContentInvalid,
		}
	}
	data, err := base64.StdEncoding.DecodeString(block.Data)
	if err != nil || base64.StdEncoding.EncodeToString(data) != block.Data {
		return attachment.SaveImageAttachment{}, &AcpContentError{
			Message: "image data must be canonical base64", Kind: ContentInvalid,
		}
	}
	return attachment.SaveImageAttachment{Data: data, MediaType: attachment.ImageMediaType(mediaType)}, nil
}

// assertImageRoute resolves the exact current route and requires explicit image
// input support.
func assertImageRoute(ctx cordis.Context, route *coreagent.ModelSelection, signal context.Context) error {
	if route == nil || route.Provider == "" || route.Model == "" {
		return &AcpContentError{
			Message: "the current model route could not be resolved for image input", Kind: ContentInvalid,
		}
	}
	runtime, ok := cordis.Get(ctx, llm.Key)
	if !ok || runtime == nil {
		return &AcpContentError{
			Message: "the current model route could not be resolved for image input", Kind: ContentInvalid,
		}
	}
	info, err := runtime.ResolveModelInfo(signal, route.Provider, route.Model)
	if err != nil {
		return &AcpContentError{
			Message: "the current model route could not be verified for image input",
			Kind:    ContentInternal, Cause: err,
		}
	}
	for _, modality := range info.InputModalities {
		if modality == llm.ModalityImage {
			return nil
		}
	}
	return &AcpContentError{
		Message: `model "` + route.Model + `" does not declare image input`, Kind: ContentInvalid,
	}
}

// SupportsACPImagePrompts determines whether initialization may truthfully
// advertise inline image prompts. Unknown service, route, capability, or
// deployment media support is negative.
func SupportsACPImagePrompts(ctx cordis.Context, provider, model string) bool {
	store, hasStore := cordis.Get(ctx, attachment.Key)
	runtime, hasRuntime := cordis.Get(ctx, llm.Key)
	if !hasStore || !hasRuntime || store == nil || runtime == nil || provider == "" || model == "" {
		return false
	}
	supported := false
	for _, mediaType := range store.ImageLimits().MediaTypes {
		if _, ok := imageMediaType(string(mediaType)); ok {
			supported = true
			break
		}
	}
	if !supported {
		return false
	}
	info, err := runtime.ResolveModelInfo(context.Background(), provider, model)
	if err != nil {
		return false
	}
	for _, modality := range info.InputModalities {
		if modality == llm.ModalityImage {
			return true
		}
	}
	return false
}

// resourceLinkText renders one baseline resource link into the core's current
// text vocabulary.
func resourceLinkText(block ACPContentBlock) string {
	name, _ := json.Marshal(block.Name)
	uri, _ := json.Marshal(block.URI)
	return "\n[resource_link name=" + string(name) + " uri=" + string(uri) + "]\n"
}

// AdmitACPPrompt admits one ACP prompt into ordered durable core content. Every
// wire block and image is validated before the ordered image batch starts
// writing; cancellation after a successful content-addressed write may leave an
// unreachable object but never queues a late user message.
func AdmitACPPrompt(
	ctx cordis.Context,
	route *coreagent.ModelSelection,
	prompt []ACPContentBlock,
	imageEnabled bool,
	signal context.Context,
) ([]llm.ContentBlock, error) {
	images := make([]attachment.SaveImageAttachment, 0, len(prompt))
	for _, block := range prompt {
		switch block.Type {
		case "text", "resource_link":
		case "image":
			if !imageEnabled {
				return nil, &AcpContentError{
					Message: "inline image prompts were not advertised by this connection", Kind: ContentInvalid,
				}
			}
			image, err := decodeImage(block)
			if err != nil {
				return nil, err
			}
			images = append(images, image)
		case "audio":
			return nil, &AcpContentError{Message: "audio prompt content is not supported", Kind: ContentInvalid}
		case "resource":
			return nil, &AcpContentError{Message: "embedded resource prompt content is not supported", Kind: ContentInvalid}
		default:
			return nil, &AcpContentError{Message: "unsupported ACP prompt content", Kind: ContentInvalid}
		}
	}

	var refs []attachment.ImageAttachmentRef
	if len(images) > 0 {
		store, ok := cordis.Get(ctx, attachment.Key)
		if !ok || store == nil {
			return nil, &AcpContentError{Message: "no attachment store is mounted", Kind: ContentInvalid}
		}
		if err := assertImageRoute(ctx, route, signal); err != nil {
			return nil, err
		}
		if err := context.Cause(signal); err != nil {
			return nil, err
		}
		saved, err := store.SaveImages(images)
		if err != nil {
			if attachment.IsImageAdmissionError(err) {
				return nil, &AcpContentError{Message: err.Error(), Kind: ContentInvalid, Cause: err}
			}
			return nil, &AcpContentError{
				Message: "unable to persist the prompt image batch", Kind: ContentInternal, Cause: err,
			}
		}
		refs = saved
		if err := context.Cause(signal); err != nil {
			return nil, err
		}
	}

	content := make([]llm.ContentBlock, 0, len(prompt))
	pendingText := strings.Builder{}
	flushText := func() {
		if pendingText.Len() == 0 {
			return
		}
		content = append(content, llm.TextBlock(pendingText.String()))
		pendingText.Reset()
	}
	imageIndex := 0
	for _, block := range prompt {
		switch block.Type {
		case "text":
			pendingText.WriteString(block.Text)
		case "resource_link":
			pendingText.WriteString(resourceLinkText(block))
		case "image":
			flushText()
			content = append(content, llm.ImageBlock(refs[imageIndex]))
			imageIndex++
		}
	}
	flushText()
	nonEmpty := false
	for _, block := range content {
		if block.Type == llm.BlockImage ||
			(block.Type == llm.BlockText && strings.TrimSpace(block.Text) != "") {
			nonEmpty = true
			break
		}
	}
	if !nonEmpty {
		return nil, &AcpContentError{Message: "empty prompt", Kind: ContentInvalid}
	}
	return content, nil
}

// AssistantBlockToACP translates one committed assistant block to ACP wire
// content. Images are re-read and integrity-verified before inline base64
// delivery; unsupported core output blocks stay off the automation wire.
func AssistantBlockToACP(ctx cordis.Context, block llm.ContentBlock) (any, error) {
	if block.Type == llm.BlockText {
		if block.Text == "" {
			return nil, nil
		}
		return ACPTextContent{Type: "text", Text: block.Text}, nil
	}
	if block.Type != llm.BlockImage {
		return nil, nil
	}
	store, ok := cordis.Get(ctx, attachment.Key)
	if !ok || store == nil {
		return nil, &AcpContentError{
			Message: "cannot deliver assistant image: no attachment store is mounted", Kind: ContentInternal,
		}
	}
	if block.Image == nil {
		return nil, &AcpContentError{
			Message: "cannot deliver assistant image: the attachment is unavailable or corrupt", Kind: ContentInternal,
		}
	}
	stored, err := store.ReadImage(context.Background(), *block.Image)
	if err != nil {
		return nil, &AcpContentError{
			Message: "cannot deliver assistant image: the attachment is unavailable or corrupt",
			Kind:    ContentInternal, Cause: err,
		}
	}
	return ACPImageContent{
		Type:     "image",
		Data:     base64.StdEncoding.EncodeToString(stored.Data),
		MimeType: string(stored.Ref.MediaType),
	}, nil
}

// asContentError reports whether err is (or wraps) an AcpContentError.
func asContentError(err error) (*AcpContentError, bool) {
	var content *AcpContentError
	if errors.As(err, &content) {
		return content, true
	}
	return nil, false
}
