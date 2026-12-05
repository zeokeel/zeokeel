// Port of DSH packages/experimental/cua-mcp/src/projection.ts.
//
// MCP projection of one DSH tool execution: text passes through, screenshots
// become inline images.

package cuamcp

import (
	"context"
	"encoding/base64"
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// ContentBlock is one MCP result content block: `text` (Text) or `image`
// (Data, MimeType).
type ContentBlock struct {
	Type     string
	Text     string
	Data     string
	MimeType string
}

// MarshalJSON writes the block in the SDK's schema field order.
func (b ContentBlock) MarshalJSON() ([]byte, error) {
	if b.Type == "image" {
		return json.Marshal(struct {
			Type     string `json:"type"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
		}{b.Type, b.Data, b.MimeType})
	}
	return marshalNoEscape(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{b.Type, b.Text})
}

// CallToolResult is an MCP `tools/call` result; IsError is written only
// when set.
type CallToolResult struct {
	Content []ContentBlock
	IsError bool
}

// MarshalJSON writes `{content, isError?}`.
func (r CallToolResult) MarshalJSON() ([]byte, error) {
	content := r.Content
	if content == nil {
		content = []ContentBlock{}
	}
	if r.IsError {
		return marshalNoEscape(struct {
			Content []ContentBlock `json:"content"`
			IsError bool           `json:"isError"`
		}{content, true})
	}
	return marshalNoEscape(struct {
		Content []ContentBlock `json:"content"`
	}{content})
}

// textBlock is one projected text block.
func textBlock(value string) ContentBlock { return ContentBlock{Type: "text", Text: value} }

// ImageStore is the part of the attachment store a projection reads.
type ImageStore interface {
	ReadImage(ctx context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error)
	ReadImageRequest(ctx context.Context, ref attachment.ImageAttachmentRef, target attachment.ImageRequestTarget) (attachment.RequestImageAttachment, error)
}

// ScreenshotDelivery is the image delivery of one projection: the request
// version the program observed, or the stored image.
type ScreenshotDelivery struct {
	// Attachments owns the durable screenshots; only its two image reads are
	// used.
	Attachments ImageStore
	// Target is the fixed request target of a screenshot, or nil to deliver
	// the stored normalized image.
	Target func(image attachment.ImageAttachmentRef) *attachment.ImageRequestTarget
}

// ProjectToolResult projects a settled `cua_run_code` outcome onto an MCP
// call result. Result text keeps the model-facing rendering, except that a
// failure's message drops DSH's `Error: ` prefix because `isError` already
// marks it. Images the program inspected, and any image a nested call
// deferred, follow in emission order as inline Base64 blocks of the version
// the program observed, so pixel coordinates in the program's text match the
// delivered image. Other block kinds are named, not rendered. signal cancels
// pending image reads; IsError mirrors the DSH outcome.
func ProjectToolResult(signal context.Context, result tools.ToolExecutionResult, deferred []llm.Message, delivery ScreenshotDelivery) (*CallToolResult, error) {
	content := []ContentBlock{}
	var failure *string
	if result.IsError && result.Error != nil {
		failure = &result.Error.Message
	}
	blocks := append([]llm.ContentBlock{}, result.Content...)
	for _, message := range deferred {
		blocks = append(blocks, message.Content...)
	}
	for _, block := range blocks {
		switch block.Type {
		case llm.BlockText:
			// A client that renders isError results adds its own error marker,
			// which DSH's rendering of the message would repeat.
			if failure != nil && block.Text == "Error: "+*failure {
				content = append(content, textBlock(*failure))
			} else {
				content = append(content, textBlock(block.Text))
			}
		case llm.BlockImage:
			var ref attachment.ImageAttachmentRef
			if block.Image != nil {
				ref = *block.Image
			}
			var data []byte
			var mediaType attachment.ImageMediaType
			if target := delivery.Target(ref); target == nil {
				stored, err := delivery.Attachments.ReadImage(signal, ref)
				if err != nil {
					return nil, err
				}
				data, mediaType = stored.Data, stored.Ref.MediaType
			} else {
				request, err := delivery.Attachments.ReadImageRequest(signal, ref, *target)
				if err != nil {
					return nil, err
				}
				data, mediaType = request.Data, request.MediaType
			}
			content = append(content, ContentBlock{Type: "image", Data: base64.StdEncoding.EncodeToString(data), MimeType: string(mediaType)})
		default:
			// Merge-extensible block kinds without an MCP rendering are named so
			// the caller sees the omission.
			content = append(content, textBlock("["+block.Type+" content omitted]"))
		}
	}
	return &CallToolResult{Content: content, IsError: result.IsError}, nil
}
