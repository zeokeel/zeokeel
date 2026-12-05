// Port of DSH packages/sdk/server/src/query-content.ts.
//
// SDK content-block validation and extraction for native command routing.

package sdkserver

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// Query content validation errors (verbatim DSH).
var (
	// ErrQueryContentEmpty reports an absent or empty contentBlocks array.
	ErrQueryContentEmpty = errors.New("session/query requires a non-empty contentBlocks array")
	// ErrContentBlockType reports a block without a string type.
	ErrContentBlockType = errors.New("SDK content blocks require a string type")
	// ErrTextBlockShape reports a text block carrying anything but text.
	ErrTextBlockShape = errors.New("SDK text blocks require only type and string text")
	// ErrEncodedImageShape reports malformed inline image fields.
	ErrEncodedImageShape = errors.New(
		"SDK encoded images require string data, a supported mimeType and an optional string name")
	// ErrImageBlockShape reports an image block with neither encoded data nor a durable reference.
	ErrImageBlockShape = errors.New("SDK image blocks require encoded data or a durable attachment reference")
	// ErrQueryContentBlank reports input with only blank text.
	ErrQueryContentBlank = errors.New("session/query requires non-blank text or non-text content")
	// ErrCommandAttachmentShape reports a native command sharing its input with unsupported content.
	ErrCommandAttachmentShape = errors.New(
		"Native SDK commands require one text block and optional encoded image blocks")
)

// supportedImageTypes are the raster MIME types an encoded image may declare.
var supportedImageTypes = map[protocol.MimeType]bool{
	protocol.MimePNG:  true,
	protocol.MimeJPEG: true,
	protocol.MimeWebP: true,
	protocol.MimeGIF:  true,
}

// QueryContent validates fields used by input routing before creating a
// Session. Ordinary prompt admission owns non-routing content.
func QueryContent(value json.RawMessage) ([]protocol.SdkPromptContentBlock, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(value, &raw); err != nil || len(raw) == 0 {
		return nil, ErrQueryContentEmpty
	}
	blocks := make([]protocol.SdkPromptContentBlock, 0, len(raw))
	for _, item := range raw {
		block, err := queryContentBlock(item)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, block)
	}
	blank := true
	for _, block := range blocks {
		if block.Encoded != nil || block.Block.Type != llm.BlockText || strings.TrimSpace(block.Block.Text) != "" {
			blank = false
			break
		}
	}
	if blank {
		return nil, ErrQueryContentBlank
	}
	return blocks, nil
}

func queryContentBlock(item json.RawMessage) (protocol.SdkPromptContentBlock, error) {
	fields, err := objectFields(item)
	if err != nil {
		return protocol.SdkPromptContentBlock{}, ErrContentBlockType
	}
	blockType, ok := fields["type"].(string)
	if !ok {
		return protocol.SdkPromptContentBlock{}, ErrContentBlockType
	}
	switch blockType {
	case llm.BlockText:
		text, ok := fields["text"].(string)
		if !ok || hasForeignKey(fields, "type", "text") {
			return protocol.SdkPromptContentBlock{}, ErrTextBlockShape
		}
		return protocol.NewPromptContentBlock(llm.TextBlock(text)), nil
	case llm.BlockImage:
		if _, encoded := fields["data"]; encoded {
			data, dataOK := fields["data"].(string)
			mimeType, mimeOK := fields["mimeType"].(string)
			name, hasName := fields["name"]
			nameText, nameOK := name.(string)
			if !dataOK || !mimeOK || !supportedImageTypes[protocol.MimeType(mimeType)] ||
				(hasName && !nameOK) || hasForeignKey(fields, "type", "data", "mimeType", "name") {
				return protocol.SdkPromptContentBlock{}, ErrEncodedImageShape
			}
			image := protocol.SdkEncodedImageBlock{Type: llm.BlockImage, Data: data, MimeType: mimeType}
			if hasName {
				image.Name = &nameText
			}
			return protocol.NewPromptContentBlockImage(image), nil
		}
		attachment, ok := fields["attachment"].(map[string]any)
		if !ok {
			return protocol.SdkPromptContentBlock{}, ErrImageBlockShape
		}
		_ = attachment
		var block llm.ContentBlock
		if err := json.Unmarshal(item, &block); err != nil {
			return protocol.SdkPromptContentBlock{}, ErrImageBlockShape
		}
		return protocol.NewPromptContentBlock(block), nil
	default:
		// Other merge-extensible content retains the existing prompt admission
		// path.
		var block llm.ContentBlock
		if err := json.Unmarshal(item, &block); err != nil {
			return protocol.SdkPromptContentBlock{}, ErrContentBlockType
		}
		return protocol.NewPromptContentBlock(block), nil
	}
}

// objectFields decodes one JSON object into its members; non-objects fail.
func objectFields(item json.RawMessage) (map[string]any, error) {
	var fields map[string]any
	if err := json.Unmarshal(item, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("not an object")
	}
	return fields, nil
}

// hasForeignKey reports a member outside the allowed set.
func hasForeignKey(fields map[string]any, allowed ...string) bool {
	for key := range fields {
		known := false
		for _, candidate := range allowed {
			if key == candidate {
				known = true
				break
			}
		}
		if !known {
			return true
		}
	}
	return false
}

// QueryCommandImages selects command images without joining text blocks or
// dropping other content: encoded images in their original order, before any
// attachment writes. textIndex is the recognized command's text block (DSH
// compares block identity).
func QueryCommandImages(blocks []protocol.SdkPromptContentBlock, textIndex int) ([]protocol.SdkEncodedImageBlock, error) {
	images := make([]protocol.SdkEncodedImageBlock, 0, len(blocks))
	for i, block := range blocks {
		if i == textIndex {
			continue
		}
		if block.Encoded == nil {
			return nil, ErrCommandAttachmentShape
		}
		images = append(images, *block.Encoded)
	}
	return images, nil
}
