// Port of DSH packages/session-query/session-query/src/extraction.ts:
// first-party semantic text extraction for session-query consumers.

package sessionquery

import (
	"strings"
	"unicode"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// eventTodoWrite is the first-party `todo/write` event of
// @deepseek-ai/dsh-tool-todo (a type-only import in DSH; decoded locally).
const eventTodoWrite = "todo/write"

type todoWriteData struct {
	Todos []struct {
		Content string `json:"content"`
		Status  string `json:"status"`
	} `json:"todos"`
}

type userMessageContent struct {
	Content []llm.ContentBlock `json:"content"`
}

// ExtractSessionEventText extracts searchable semantic text from one
// first-party session event: newline-joined semantic text, or "" when
// non-searchable. Structural boundaries, embedded raw streams, request
// envelopes, and unknown events contribute no text.
func ExtractSessionEventText(event session.SessionEvent) string {
	switch event.Type {
	case session.EventUserMessage:
		data, err := session.DecodeData[userMessageContent](event)
		if err != nil {
			return ""
		}
		return contentText(data.Content)
	case session.EventAssistantMessage:
		data, err := session.DecodeData[session.AssistantMessageData](event)
		if err != nil {
			return ""
		}
		return contentText(data.Message.Content)
	case session.EventToolCall:
		data, err := session.DecodeData[session.ToolCallData](event)
		if err != nil {
			return ""
		}
		return joinText([]string{data.Name, data.Arguments})
	case session.EventToolResult:
		data, err := session.DecodeData[session.ToolResultData](event)
		if err != nil {
			return ""
		}
		name, code := "", ""
		if data.Error != nil {
			name, code = data.Error.Name, data.Error.Code
		}
		return joinText([]string{contentText(data.Message.Content), name, code})
	case eventTodoWrite:
		data, err := session.DecodeData[todoWriteData](event)
		if err != nil {
			return ""
		}
		parts := []string{}
		for _, todo := range data.Todos {
			parts = append(parts, todo.Status, todo.Content)
		}
		return joinText(parts)
	case session.EventTurnEnd:
		data, err := session.DecodeData[session.TurnEndData](event)
		if err != nil {
			return ""
		}
		return turnEndText(data.Reason)
	}
	// SessionEventMap is merge-extensible. Unknown events remain
	// non-searchable until a concrete first-party consumer defines semantics.
	return ""
}

func turnEndText(reason session.TurnEndReason) string {
	switch reason.Kind {
	case session.TurnEndError:
		message := ""
		if reason.Error != nil {
			message = reason.Error.Message
		}
		return joinText([]string{"error", message})
	case session.TurnEndAborted:
		return "aborted"
	case session.TurnEndMaxTokens, session.TurnEndInterrupted:
		return reason.Kind
	}
	// TurnEndReasonMap is merge-extensible. Unknown outcomes stay out.
	return ""
}

func contentText(content []llm.ContentBlock) string {
	parts := []string{}
	for _, block := range content {
		switch block.Type {
		case llm.BlockText:
			parts = append(parts, block.Text)
		case llm.BlockToolCall:
			parts = append(parts, block.Name, block.Arguments)
		}
	}
	return joinText(parts)
}

// isJSWhitespace is JavaScript's `\s` (and String#trim) set.
func isJSWhitespace(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF }

func jsTrim(text string) string { return strings.TrimFunc(text, isJSWhitespace) }

func joinText(parts []string) string {
	kept := []string{}
	for _, part := range parts {
		if trimmed := jsTrim(part); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, "\n")
}
