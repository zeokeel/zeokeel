// Port of DSH packages/llm/llm-pi-ai/src/context.ts.

package llmpiai

import (
	"context"
	"encoding/base64"
	"math"
	"strings"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// prefixDigests is prefix-binding.ts PrefixDigests (keyed by message identity).
type prefixDigests map[*piMessage]string

func textBlocks(content []llm.ContentBlock) []piContent {
	var out []piContent
	for _, block := range content {
		if block.Type == llm.BlockText && block.Text != "" {
			out = append(out, piContent{Type: piText, Text: block.Text})
		}
	}
	return out
}

func systemText(content []llm.ContentBlock) string {
	return llm.ExtractTextContent(content, llm.ExtractTextOptions{Separator: "\n\n", Trim: true})
}

func toolResultOf(message llm.Message, toolNames map[llm.ToolCallID]string, content []piContent) *piMessage {
	name, ok := toolNames[message.ToolCallID]
	if !ok {
		name = "unknown"
	}
	if len(content) == 0 {
		content = []piContent{{Type: piText, Text: "(no output)"}}
	}
	return &piMessage{Role: roleToolResult, ToolCallID: string(message.ToolCallID), ToolName: name, Content: content,
		IsError: message.IsError != nil && *message.IsError}
}

func assertSupportedHistory(messages []llm.Message) error {
	for _, message := range messages {
		if message.Role != llm.RoleDeveloper {
			for _, block := range message.Content {
				if block.Type == llm.BlockToolAddition || block.Type == llm.BlockToolRemoval {
					return llm.NewLlmError("Tool-change blocks require developer role", "UNSUPPORTED_CONTENT", nil)
				}
			}
		}
		if message.Role != llm.RoleUser && message.Role != llm.RoleTool && llm.ContentHasImage(message.Content) {
			return llm.NewLlmError("pi-ai cannot represent an image in an in-history "+message.Role+" message", "UNSUPPORTED_CONTENT", nil)
		}
		if message.Role == llm.RoleSystem {
			for _, block := range message.Content {
				if block.Type != llm.BlockText {
					return llm.NewLlmError("pi-ai cannot represent non-text system messages", "UNSUPPORTED_CONTENT", nil)
				}
			}
		}
	}
	return nil
}

func userContent(blocks []llm.ContentBlock, requestImages map[llm.AttachmentID]llm.RequestImageAttachment, access llm.ImageAttachmentAccessResolver) []piContent {
	var content []piContent
	for _, block := range blocks {
		switch block.Type {
		case llm.BlockText:
			if block.Text != "" {
				content = append(content, piContent{Type: piText, Text: block.Text})
			}
		case llm.BlockImage:
			if block.Image == nil {
				continue
			}
			version := requestImages[block.Image.AttachmentID]
			content = append(content,
				piContent{Type: piText, Text: llm.RequestImageHandleText(*block.Image, version.Width, version.Height, access(*block.Image))},
				piContent{Type: piImage, Data: base64.StdEncoding.EncodeToString(version.Data), MimeType: string(version.MediaType)})
		}
	}
	return content
}

func piToolOf(tool llm.ToolSchema) piTool {
	return piTool{Name: tool.Name, Description: tool.Description, Parameters: tool.Parameters}
}

func toolsOf(options *llm.GenerateOptions) []piTool {
	var out []piTool
	for _, tool := range options.Tools {
		if !tool.DeferLoading {
			out = append(out, piToolOf(tool))
		}
	}
	return out
}

func splitSystemPrompt(options *llm.GenerateOptions) (*string, []llm.Message) {
	var parts []string
	if options.System != nil && *options.System != "" {
		parts = append(parts, *options.System)
	}
	end := 0
	for _, message := range options.Messages {
		if message.Role != llm.RoleSystem {
			break
		}
		if text := systemText(message.Content); text != "" {
			parts = append(parts, text)
		}
		end++
	}
	if prompt := strings.Join(parts, "\n\n"); prompt != "" {
		return &prompt, options.Messages[end:]
	}
	return nil, options.Messages[end:]
}

func newPiContext(systemPrompt *string, options *llm.GenerateOptions, messages []*piMessage) *piContext {
	return &piContext{SystemPrompt: systemPrompt, Messages: messages, Tools: toolsOf(options)}
}

func appendDeveloper(message llm.Message, options *llm.GenerateOptions, messages []*piMessage) ([]*piMessage, error) {
	content := systemText(message.Content)
	var added []piTool
	var removed []string
	for _, block := range message.Content {
		switch block.Type {
		case llm.BlockText:
		case llm.BlockToolAddition:
			found := false
			for _, tool := range options.Tools {
				if tool.Name == block.ToolName {
					added = append(added, piToolOf(tool))
					found = true
					break
				}
			}
			if !found {
				return nil, llm.NewLlmError(`pi-ai tool update references undeclared tool "`+block.ToolName+`"`, "INVALID_REQUEST", nil)
			}
		case llm.BlockToolRemoval:
			removed = append(removed, block.ToolName)
		default:
			return nil, llm.NewLlmError("pi-ai cannot represent developer content "+string(block.Type), "UNSUPPORTED_CONTENT", nil)
		}
	}
	if content == "" && len(added) == 0 && len(removed) == 0 {
		return messages, nil
	}
	return append(messages, &piMessage{Role: roleSystem, SystemText: content, ToolsAdded: added, ToolsRemoved: removed}), nil
}

// historyState carries the shared conversion state of one request.
type historyState struct {
	options                        *llm.GenerateOptions
	messages                       []*piMessage
	toolNames                      map[llm.ToolCallID]string
	supportsMidConvoSystemMessages bool
	onReplayDegrade                func(reason string)
	digests                        prefixDigests
}

func (s *historyState) appendShared(message llm.Message) (bool, error) {
	switch message.Role {
	case llm.RoleDeveloper:
		next, err := appendDeveloper(message, s.options, s.messages)
		if err != nil {
			return true, err
		}
		s.messages = next
		return true, nil
	case llm.RoleSystem:
		if content := systemText(message.Content); content != "" {
			if s.supportsMidConvoSystemMessages {
				s.messages = append(s.messages, &piMessage{Role: roleSystem, SystemText: content})
			} else {
				reminder := strings.ReplaceAll(content, "</system-reminder>", `<\/system-reminder>`)
				text := "<system-reminder>\n" + reminder + "\n</system-reminder>"
				s.messages = append(s.messages, &piMessage{Role: roleUser, UserText: &text})
			}
		}
		return true, nil
	case llm.RoleAssistant:
		assistant, err := toPiAssistant(message, s.onReplayDegrade, s.digests)
		if err != nil {
			return true, err
		}
		for _, block := range assistant.Content {
			if block.Type == piToolCall {
				s.toolNames[llm.ToolCallID(block.ID)] = block.Name
			}
		}
		s.messages = append(s.messages, assistant)
		return true, nil
	}
	return false, nil
}

func textOnlyContext(options *llm.GenerateOptions, supportsMidConvo bool, onReplayDegrade func(string), digests prefixDigests) (*piContext, error) {
	if err := assertSupportedHistory(options.Messages); err != nil {
		return nil, err
	}
	systemPrompt, history := splitSystemPrompt(options)
	state := &historyState{options: options, toolNames: map[llm.ToolCallID]string{}, supportsMidConvoSystemMessages: supportsMidConvo, onReplayDegrade: onReplayDegrade, digests: digests}
	for _, message := range history {
		if llm.ContentHasImage(message.Content) {
			return nil, llm.NewLlmError("pi-ai image conversion requires the durable attachment service", "UNSUPPORTED_CONTENT", nil)
		}
		handled, err := state.appendShared(message)
		if err != nil {
			return nil, err
		}
		if handled {
			continue
		}
		if message.Role == llm.RoleTool {
			state.messages = append(state.messages, toolResultOf(message, state.toolNames, textBlocks(message.Content)))
			continue
		}
		state.messages = append(state.messages, &piMessage{Role: roleUser, Content: textBlocks(message.Content)})
	}
	return newPiContext(systemPrompt, options, state.messages), nil
}

// piImageRequestContext is context.ts PiImageRequestContext.
type piImageRequestContext struct {
	attachments              attachment.AttachmentStore
	resolveImageAccess       llm.ImageAttachmentAccessResolver
	maxRequestImageBytes     *int
	maxRequestImages         *int
	imageOffloadCountQuantum *int
	requestImagePolicy       *piImageRequestBudget
}

func optionalLimit(v *int) float64 {
	if v == nil {
		return math.Inf(1)
	}
	return float64(*v)
}

// requestImageTarget is context.ts requestImageTarget.
func requestImageTarget(ref llm.ImageAttachmentRef, budget piImageRequestBudget) llm.ImageRequestTarget {
	dims := attachment.RequestImageDimensions(ref.Width, ref.Height, float64(budget.maxPixels), optionalLimit(budget.maxWidth), optionalLimit(budget.maxHeight))
	return llm.ImageRequestTarget{Width: dims.Width, Height: dims.Height, MaxImageBytes: budget.maxImageBytes, ImageTargetBytes: budget.maxImageBytes}
}

func int64Ptr(v *int) *int64 {
	if v == nil {
		return nil
	}
	n := int64(*v)
	return &n
}

// toPiContext is context.ts toPiContext.
func toPiContext(signal context.Context, options *llm.GenerateOptions, images *piImageRequestContext, onReplayDegrade func(string), supportsMidConvo bool, digests prefixDigests) (*piContext, error) {
	if images == nil {
		return textOnlyContext(options, supportsMidConvo, onReplayDegrade, digests)
	}
	policy := piImageRequestBudget{maxPixels: defaultRequestImagePixelBudget, maxImageBytes: defaultRequestImageMaxBytes}
	if images.requestImagePolicy != nil {
		policy = *images.requestImagePolicy
	}
	if err := assertSupportedHistory(options.Messages); err != nil {
		return nil, err
	}
	systemPrompt, history := splitSystemPrompt(options)
	requestImages := map[llm.AttachmentID]llm.RequestImageAttachment{}
	for _, ref := range llm.UniqueRequestImageRefs(history) {
		version, err := images.attachments.ReadImageRequest(signal, ref, requestImageTarget(ref, policy))
		if err != nil {
			return nil, err
		}
		requestImages[ref.AttachmentID] = version
	}
	failure := llm.RequestImageBudgetFailure(history, requestImages, llm.LlmImageRequestBudget{
		Representation: "base64", MaxBytes: int64Ptr(images.maxRequestImageBytes), MaxImages: int64Ptr(images.maxRequestImages),
		CountQuantum: int64Ptr(images.imageOffloadCountQuantum),
	}, "pi-ai request images exceed the route image budget")
	if failure != nil {
		return nil, llm.LlmErrorFromFailure(*failure, nil)
	}
	exact := llm.ProjectOffloadedImages(history, func(ref llm.ImageAttachmentRef) string {
		return llm.OffloadedImageText(ref, images.resolveImageAccess(ref))
	})
	state := &historyState{options: options, toolNames: map[llm.ToolCallID]string{}, supportsMidConvoSystemMessages: supportsMidConvo, onReplayDegrade: onReplayDegrade, digests: digests}
	for _, message := range exact {
		handled, err := state.appendShared(message)
		if err != nil {
			return nil, err
		}
		if handled {
			continue
		}
		content := userContent(message.Content, requestImages, images.resolveImageAccess)
		if message.Role == llm.RoleTool {
			state.messages = append(state.messages, toolResultOf(message, state.toolNames, content))
			continue
		}
		state.messages = append(state.messages, &piMessage{Role: roleUser, Content: content})
	}
	return newPiContext(systemPrompt, options, state.messages), nil
}
