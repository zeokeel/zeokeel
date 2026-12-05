// Port of DSH packages/acp/acp/src/updates.ts.
//
// Standard ACP updates derived from committed DSH session events.

package acp

import (
	"context"
	"encoding/json"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/llm/token-meter"
)

// SessionUpdate is one ACP `session/update` payload. The variants share this
// struct; SessionUpdate names the variant.
type SessionUpdate struct {
	// SessionUpdate is the variant tag.
	SessionUpdate string `json:"sessionUpdate"`
	// MessageID is the assistant message identity for chunk variants.
	MessageID string `json:"messageId,omitempty"`
	// Content is the chunk content (text or image) for chunk variants, or the
	// ordered tool-call content for `tool_call_update`.
	Content any `json:"content,omitempty"`
	// ToolCallID/title/kind/status/rawInput describe tool-call variants.
	ToolCallID string `json:"toolCallId,omitempty"`
	Title      string `json:"title,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Status     string `json:"status,omitempty"`
	RawInput   any    `json:"rawInput,omitempty"`
	// Used/Size are the usage variant.
	Used int `json:"used,omitempty"`
	Size int `json:"size,omitempty"`
	// ConfigOptions is the config-option update variant.
	ConfigOptions []SessionConfigOption `json:"configOptions,omitempty"`
}

// ACP update variant tags.
const (
	UpdateAgentThoughtChunk = "agent_thought_chunk"
	UpdateAgentMessageChunk = "agent_message_chunk"
	UpdateToolCall          = "tool_call"
	UpdateToolCallUpdate    = "tool_call_update"
	UpdateUsage             = "usage_update"
	UpdateConfigOption      = "config_option_update"
)

// AssistantUpdates converts one committed assistant message and its context
// usage in block order.
func AssistantUpdates(ctx cordis.Context, sess *session.Session, event session.SessionEvent) ([]SessionUpdate, error) {
	var data session.AssistantMessageData
	if err := event.DecodeData(&data); err != nil {
		return nil, err
	}
	updates := make([]SessionUpdate, 0, len(data.Message.Content)+1)
	for _, block := range data.Message.Content {
		if block.Type == llm.BlockReasoning {
			if block.Text == "" {
				continue
			}
			updates = append(updates, SessionUpdate{
				SessionUpdate: UpdateAgentThoughtChunk,
				MessageID:     string(data.Message.ID),
				Content:       ACPTextContent{Type: "text", Text: block.Text},
			})
			continue
		}
		content, err := AssistantBlockToACP(ctx, block)
		if err != nil {
			return nil, err
		}
		if content != nil {
			updates = append(updates, SessionUpdate{
				SessionUpdate: UpdateAgentMessageChunk,
				MessageID:     string(data.Message.ID),
				Content:       content,
			})
		}
	}
	if usage, ok := UsageUpdate(ctx, sess, data); ok {
		updates = append(updates, usage)
	}
	return updates, nil
}

// ToolCallUpdate starts one generic ACP tool lifecycle from the durable call
// fact.
func ToolCallUpdate(event session.SessionEvent) (SessionUpdate, error) {
	var data session.ToolCallData
	if err := event.DecodeData(&data); err != nil {
		return SessionUpdate{}, err
	}
	return SessionUpdate{
		SessionUpdate: UpdateToolCall,
		ToolCallID:    string(data.CallID),
		Title:         data.Name,
		Kind:          "other",
		Status:        "in_progress",
		RawInput:      parseToolArguments(data.Arguments),
	}, nil
}

// ToolResultUpdate finishes one generic ACP tool lifecycle from its committed
// model-facing result.
func ToolResultUpdate(ctx cordis.Context, event session.SessionEvent) (SessionUpdate, error) {
	var data session.ToolResultData
	if err := event.DecodeData(&data); err != nil {
		return SessionUpdate{}, err
	}
	content := make([]any, 0, len(data.Message.Content))
	for _, block := range data.Message.Content {
		converted, err := AssistantBlockToACP(ctx, block)
		if err != nil {
			return SessionUpdate{}, err
		}
		if converted != nil {
			content = append(content, map[string]any{"type": "content", "content": converted})
		}
	}
	status := "completed"
	if data.Message.IsError != nil && *data.Message.IsError {
		status = "failed"
	}
	return SessionUpdate{
		SessionUpdate: UpdateToolCallUpdate,
		ToolCallID:    string(data.Message.ToolCallID),
		Status:        status,
		Content:       content,
	}, nil
}

// UsageUpdate reports current context occupancy only when DSH has both usage and
// capacity facts.
func UsageUpdate(ctx cordis.Context, sess *session.Session, data session.AssistantMessageData) (SessionUpdate, bool) {
	if data.Usage == nil {
		return SessionUpdate{}, false
	}
	contextInfo := sess.RequestContext()
	if contextInfo == nil || contextInfo.ContextWindow == nil || *contextInfo.ContextWindow <= 0 {
		return SessionUpdate{}, false
	}
	service, ok := cordis.Get(ctx, tokenmeter.Key)
	if !ok || service == nil {
		return SessionUpdate{}, false
	}
	measure, err := service.Measure(sess, nil)
	if err != nil {
		return SessionUpdate{}, false
	}
	return SessionUpdate{
		SessionUpdate: UpdateUsage,
		Used:          measure.TotalTokens,
		Size:          *contextInfo.ContextWindow,
	}, true
}

// parseToolArguments preserves malformed model output as opaque input instead of
// dropping the call update.
func parseToolArguments(value string) any {
	var parsed any
	if err := json.Unmarshal([]byte(value), &parsed); err != nil {
		return value
	}
	return parsed
}

var _ = context.Background
