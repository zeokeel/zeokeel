// Port of DSH packages/llm/llm-deepseek/src/images.ts.
//
// Deterministic Messages image preparation for Files references and bounded
// inline fallback.

package llmdeepseek

import (
	"context"
	"fmt"
	"slices"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// assertImagesFit requires durable offload under the budget of this Messages
// transport attempt.
func assertImagesFit(messages []llm.Message, images *requestImages, connection *DeepSeekConnectionOptions, representation string) error {
	maxBytes, byteQuantum := connection.MaxRequestFilesBytes, connection.ImageOffloadByteQuantum
	if representation != "raw" {
		maxBytes, byteQuantum = connection.MaxInlineRequestImageBytes, connection.InlineImageOffloadByteQuantum
	}
	failure := llm.RequestImageBudgetFailure(messages, images.versions, llm.LlmImageRequestBudget{
		Representation: representation,
		MaxBytes:       ptr(int64(maxBytes)),
		MaxImages:      ptr(int64(connection.MaxImagesPerRequest)),
		ByteQuantum:    ptr(int64(byteQuantum)),
		CountQuantum:   ptr(int64(connection.ImageOffloadCountQuantum)),
	}, fmt.Sprintf("DeepSeek Messages %s request images exceed the route budget", representation))
	if failure != nil {
		return llm.LlmErrorFromFailure(*failure, nil)
	}
	return nil
}

// prepareImages normalizes retained image references before converting
// Messages content: projected history and prepared image bytes keyed by
// attachment id. history is never mutated.
func prepareImages(
	ctx context.Context, history []llm.Message, connection *DeepSeekConnectionOptions, modelID string,
	attachments attachment.AttachmentStore, access llm.ImageAttachmentAccessResolver,
) ([]llm.Message, *requestImages, error) {
	images := newRequestImages()
	messages := llm.ProjectOffloadedImages(history, func(ref llm.ImageAttachmentRef) string {
		return llm.OffloadedImageText(ref, access(ref))
	})
	refs := llm.UniqueRequestImageRefs(messages)
	if len(refs) == 0 {
		return messages, images, nil
	}
	model := connection.model(modelID)
	if model == nil || !slices.Contains(model.InputModalities, llm.ModalityImage) || attachments == nil {
		return nil, nil, llm.NewLlmError("DeepSeek Messages image input requires a vision model and attachment service", "UNSUPPORTED_CONTENT", nil)
	}
	for _, message := range messages {
		if message.Role != llm.RoleUser && message.Role != llm.RoleTool && llm.ContentHasImage(message.Content) {
			return nil, nil, llm.NewLlmError("DeepSeek Messages supports images only in user messages and tool results", "UNSUPPORTED_CONTENT", nil)
		}
	}
	for _, ref := range refs {
		version, err := attachments.ReadImageRequest(ctx, ref, ResolveRequestImageTarget(*model, ref.Width, ref.Height))
		if err != nil {
			return nil, nil, err
		}
		images.set(ref.AttachmentID, version)
	}
	if err := assertImagesFit(messages, images, connection, "raw"); err != nil {
		return nil, nil, err
	}
	return messages, images, nil
}

// inlineImages requires logged offload before retrying images that exceed
// the inline budget; history is returned unchanged.
func inlineImages(messages []llm.Message, images *requestImages, connection *DeepSeekConnectionOptions) ([]llm.Message, error) {
	if err := assertImagesFit(messages, images, connection, "base64"); err != nil {
		return nil, err
	}
	return messages, nil
}

// prepareFileIDs resolves retained images to Files ids, recording every
// occurrence for failure diagnostics.
func prepareFileIDs(messages []llm.Message, images *requestImages, files *RequestFiles) (map[llm.AttachmentID]DeepSeekFileID, error) {
	ids, err := files.resolveAll(images)
	if err != nil {
		return nil, err
	}
	for index, message := range messages {
		image := 0
		for _, block := range message.Content {
			if block.Type != llm.BlockImage || block.Image == nil {
				continue
			}
			image++
			files.record(images.versions[block.Image.AttachmentID], ids[block.Image.AttachmentID], ImageWireLocation{Message: index + 1, Image: image})
		}
	}
	return ids, nil
}
