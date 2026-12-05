// Port of DSH packages/llm/llm-deepseek/src/serialize.ts.
//
// Map system snapshots, tool changes, and conversation turns to Messages
// using the configured route capability.

package llmdeepseek

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

func unsupported(what string) error {
	return llm.NewLlmError("DeepSeek Messages cannot represent "+what, "UNSUPPORTED_CONTENT", nil)
}

// toolInput re-encodes historical arguments; arguments Messages cannot
// represent use empty input, durable content stays unchanged.
func toolInput(raw string) json.RawMessage {
	encoded, node, err := stringifyJSON([]byte(raw))
	if err != nil || node.kind != '{' {
		return json.RawMessage("{}")
	}
	return encoded
}

func assistantBlocks(message llm.Message, model string, onReplayDegrade func(string)) ([]WireBlock, error) {
	replay, err := readReplay(message, model, onReplayDegrade)
	if err != nil {
		return nil, err
	}
	out := []WireBlock{}
	for index, block := range message.Content {
		switch block.Type {
		case llm.BlockText:
			if block.Text != "" {
				out = append(out, WireBlock{Type: wireText, Text: block.Text})
			}
		case llm.BlockReasoning:
			wire := WireBlock{Type: wireThinking, Thinking: block.Text}
			if replay != nil && index < len(replay) && replay[index].Signature != nil {
				wire.Signature = ptr(*replay[index].Signature)
			}
			out = append(out, wire)
		case llm.BlockToolCall:
			out = append(out, WireBlock{Type: wireToolUse, ID: string(block.ID), Name: block.Name, Input: toolInput(block.Arguments)})
		default:
			return nil, unsupported("assistant content " + block.Type)
		}
	}
	return out, nil
}

// Serialize serializes one complete request using already prepared image
// bytes. User and tool-result content omits reasoning and tool-call blocks.
// Empty assistant text blocks and empty user/assistant messages are skipped;
// empty tool results retain their call ids. Developer messages, already
// projected for this route by LlmRuntime, become system-role updates after the
// preceding user turn, with tool changes as `tool_addition` and
// `tool_removal` references. fileIDs nil selects inline image bytes.
func Serialize(
	options *llm.GenerateOptions, connection *DeepSeekConnectionOptions, history []llm.Message,
	images map[llm.AttachmentID]llm.RequestImageAttachment, access llm.ImageAttachmentAccessResolver,
	onReplayDegrade func(reason string), fileIDs map[llm.AttachmentID]DeepSeekFileID,
) (WireRequest, error) {
	model := connection.model(options.Model)
	inHistory := model != nil && model.SystemPromptUpdate == llm.SystemPromptUpdateInHistory
	input := func(blocks []llm.ContentBlock) ([]WireBlock, error) {
		out := []WireBlock{}
		for _, block := range blocks {
			switch block.Type {
			case llm.BlockText:
				if block.Text != "" {
					out = append(out, WireBlock{Type: wireText, Text: block.Text})
				}
				continue
			case llm.BlockReasoning, llm.BlockToolCall:
				continue
			case llm.BlockImage:
			default:
				return nil, unsupported("user/tool-result content " + block.Type)
			}
			ref := *block.Image
			version, ok := images[ref.AttachmentID]
			if !ok {
				return nil, llm.NewLlmError("DeepSeek Messages request image is missing", "INVALID_REQUEST", nil)
			}
			fileID, hasFile := fileIDs[ref.AttachmentID]
			if fileIDs != nil && !hasFile {
				return nil, llm.NewLlmError("DeepSeek Messages request file id is missing", "INVALID_REQUEST", nil)
			}
			var accessed *llm.ImageAttachmentAccess
			if access != nil {
				accessed = access(ref)
			}
			out = append(out, WireBlock{Type: wireText, Text: llm.RequestImageHandleText(ref, version.Width, version.Height, accessed)})
			if hasFile {
				out = append(out, WireBlock{Type: wireImage, Source: &WireImageSource{Type: wireSourceFile, FileID: fileID}})
			} else {
				out = append(out, WireBlock{Type: wireImage, Source: &WireImageSource{
					Type: wireSourceB64, MediaType: string(version.MediaType), Data: base64.StdEncoding.EncodeToString(version.Data),
				}})
			}
		}
		return out, nil
	}
	messages := []*WireMessage{}
	historySystem := ""
	systemUpdates := []*WireMessage{}
	last := func() *WireMessage {
		if len(messages) == 0 {
			return nil
		}
		return messages[len(messages)-1]
	}
	// Harness admits system updates before user input. Messages places the same
	// update after that user/tool-result turn and before the next assistant.
	flushSystemUpdates := func() error {
		if len(systemUpdates) == 0 {
			return nil
		}
		if previous := last(); previous == nil || previous.Role != llm.RoleUser {
			return unsupported("system update without a preceding user or tool-result turn")
		}
		messages = append(messages, systemUpdates...)
		systemUpdates = nil
		return nil
	}
	for _, message := range history {
		if message.Role == llm.RoleDeveloper {
			content := []WireBlock{}
			for _, block := range message.Content {
				switch block.Type {
				case llm.BlockText:
					if block.Text != "" {
						content = append(content, WireBlock{Type: wireText, Text: block.Text})
					}
				case llm.BlockToolAddition:
					content = append(content, WireBlock{Type: wireToolAdd, ToolName: block.ToolName})
				case llm.BlockToolRemoval:
					content = append(content, WireBlock{Type: wireToolRemove, ToolName: block.ToolName})
				default:
					return WireRequest{}, unsupported("developer content " + block.Type)
				}
			}
			if len(content) > 0 {
				systemUpdates = append(systemUpdates, &WireMessage{Role: llm.RoleSystem, Content: content})
			}
			continue
		}
		if slices.ContainsFunc(message.Content, func(block llm.ContentBlock) bool {
			return block.Type == llm.BlockToolAddition || block.Type == llm.BlockToolRemoval
		}) {
			return WireRequest{}, unsupported("tool-change blocks outside developer messages")
		}
		if message.Role == llm.RoleSystem {
			if slices.ContainsFunc(message.Content, func(block llm.ContentBlock) bool { return block.Type != llm.BlockText }) {
				return WireRequest{}, unsupported("non-text system message")
			}
			text := llm.ExtractTextContent(message.Content, llm.ExtractTextOptions{Separator: "\n\n", Trim: true})
			if text == "" {
				continue
			}
			if inHistory && len(messages) > 0 {
				systemUpdates = append(systemUpdates, &WireMessage{Role: llm.RoleSystem, Content: []WireBlock{{Type: wireText, Text: text}}})
			} else {
				historySystem = joinNonEmpty([]string{historySystem, text}, "\n\n")
			}
			continue
		}
		var content []WireBlock
		var err error
		switch message.Role {
		case llm.RoleAssistant:
			content, err = assistantBlocks(message, options.Model, onReplayDegrade)
		case llm.RoleTool:
			var results []WireBlock
			results, err = input(message.Content)
			result := WireBlock{Type: wireToolResult, ToolUseID: string(message.ToolCallID), Content: results}
			if message.IsError != nil {
				result.IsError = ptr(*message.IsError)
			}
			content = []WireBlock{result}
		default:
			content, err = input(message.Content)
		}
		if err != nil {
			return WireRequest{}, err
		}
		if (message.Role == llm.RoleUser || message.Role == llm.RoleAssistant) && len(content) == 0 {
			continue
		}
		if message.Role == llm.RoleAssistant {
			if err := flushSystemUpdates(); err != nil {
				return WireRequest{}, err
			}
		}
		wireRole := message.Role
		if wireRole == llm.RoleTool {
			wireRole = llm.RoleUser
		}
		if previous := last(); previous != nil && previous.Role == wireRole {
			previous.Content = append(previous.Content, content...)
		} else {
			messages = append(messages, &WireMessage{Role: wireRole, Content: content})
		}
	}
	if err := flushSystemUpdates(); err != nil {
		return WireRequest{}, err
	}
	pending := map[string]bool{}
	for _, message := range messages {
		switch message.Role {
		case llm.RoleAssistant:
			pending = map[string]bool{}
			calls := 0
			for _, block := range message.Content {
				if block.Type == wireToolUse {
					calls++
					pending[block.ID] = true
				}
			}
			if len(pending) != calls {
				return WireRequest{}, llm.NewLlmError("DeepSeek Messages duplicate tool call id", "INVALID_REQUEST", nil)
			}
		case llm.RoleUser:
			results, rest := []WireBlock{}, []WireBlock{}
			for _, block := range message.Content {
				if block.Type == wireToolResult {
					results = append(results, block)
				} else {
					rest = append(rest, block)
				}
			}
			for _, result := range results {
				if !pending[result.ToolUseID] {
					return WireRequest{}, llm.NewLlmError("DeepSeek Messages tool result has no matching call", "INVALID_REQUEST", nil)
				}
				delete(pending, result.ToolUseID)
			}
			if len(pending) > 0 {
				return WireRequest{}, llm.NewLlmError("DeepSeek Messages tool calls need immediate results", "INVALID_REQUEST", nil)
			}
			message.Content = append(results, rest...)
		}
	}
	if len(pending) > 0 {
		return WireRequest{}, llm.NewLlmError("DeepSeek Messages history ends with unresolved tools", "INVALID_REQUEST", nil)
	}
	effort := string(options.ReasoningEffort)
	if effort == "" {
		effort = connection.Defaults.ReasoningEffort
	}
	if effort == "" {
		effort = "high"
		if connection.Defaults.Thinking == "disabled" {
			effort = "off"
		}
	}
	if !slices.Contains([]string{"off", "low", "high", "max"}, effort) || (connection.Defaults.Thinking == "disabled" && effort != "off") {
		return WireRequest{}, llm.NewLlmError("DeepSeek Messages does not support reasoning effort "+effort, "UNSUPPORTED_REASONING_EFFORT", nil)
	}
	system := ""
	if options.System != nil {
		system = *options.System
	}
	request := WireRequest{
		Model: options.Model, Messages: make([]WireMessage, 0, len(messages)),
		System:   joinNonEmpty([]string{system, historySystem}, "\n\n"),
		Thinking: "enabled", Temperature: options.Temperature, StopSequences: options.Stop,
	}
	for _, message := range messages {
		request.Messages = append(request.Messages, *message)
	}
	switch {
	case options.MaxTokens != nil:
		request.MaxTokens = float64(*options.MaxTokens)
	case model != nil && model.MaxTokens != nil:
		request.MaxTokens = *model.MaxTokens
	default:
		request.MaxTokens = connection.MaxTokens
	}
	if effort == "off" {
		request.Thinking = "disabled"
	} else {
		request.Effort = effort
	}
	if options.Tools != nil {
		request.Tools = make([]WireTool, 0, len(options.Tools))
		for _, tool := range options.Tools {
			schema := json.RawMessage(tool.Parameters)
			if encoded, _, err := stringifyJSON(tool.Parameters); err == nil {
				schema = encoded
			}
			request.Tools = append(request.Tools, WireTool{
				Name: tool.Name, Description: tool.Description, InputSchema: schema, DeferLoading: tool.DeferLoading,
			})
		}
	}
	return request, nil
}

// joinNonEmpty is `[...].filter(Boolean).join(separator)`.
func joinNonEmpty(parts []string, separator string) string {
	kept := []string{}
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, separator)
}
