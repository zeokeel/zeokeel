// Port of DSH packages/llm/llm-deepseek/src/wire-types.ts.
//
// DeepSeek's supported subset of the Anthropic Messages request protocol.
// Each type marshals with the key order DSH's object literals produce, since
// the server sees these bytes.

package llmdeepseek

import (
	"encoding/json"
)

// Wire block types.
const (
	wireText        = "text"
	wireImage       = "image"
	wireToolAdd     = "tool_addition"
	wireToolRemove  = "tool_removal"
	wireThinking    = "thinking"
	wireToolUse     = "tool_use"
	wireToolResult  = "tool_result"
	wireSourceB64   = "base64"
	wireSourceFile  = "file"
	wireToolRefType = "tool_reference"
)

// WireImageSource is an inline (`base64`) or file-referenced (`file`) image source.
type WireImageSource struct {
	Type      string
	MediaType string
	Data      string
	FileID    DeepSeekFileID
}

// MarshalJSON writes `{type, media_type, data}` or `{type, file_id}`.
func (s WireImageSource) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("type", s.Type)
	if s.Type == wireSourceFile {
		w.field("file_id", s.FileID)
	} else {
		w.field("media_type", s.MediaType)
		w.field("data", s.Data)
	}
	return w.bytes()
}

// WireBlock is the content serialized into one Messages conversation turn.
type WireBlock struct {
	Type string
	// Text (text).
	Text string
	// Source (image).
	Source *WireImageSource
	// ToolName (tool_addition / tool_removal).
	ToolName string
	// Thinking and Signature (thinking; Signature nil = absent).
	Thinking  string
	Signature *string
	// ID, Name, Input (tool_use; Input is encoded JSON).
	ID    string
	Name  string
	Input json.RawMessage
	// ToolUseID, Content, IsError (tool_result).
	ToolUseID string
	Content   []WireBlock
	IsError   *bool
}

// MarshalJSON writes the block with DSH's key order.
func (b WireBlock) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("type", b.Type)
	switch b.Type {
	case wireText:
		w.field("text", b.Text)
	case wireImage:
		w.field("source", b.Source)
	case wireToolAdd, wireToolRemove:
		tool := newObjectWriter()
		tool.field("type", wireToolRefType)
		tool.field("name", b.ToolName)
		encoded, err := tool.bytes()
		if err != nil {
			return nil, err
		}
		w.raw("tool", encoded)
	case wireThinking:
		w.field("thinking", b.Thinking)
		if b.Signature != nil {
			w.field("signature", *b.Signature)
		}
	case wireToolUse:
		w.field("id", b.ID)
		w.field("name", b.Name)
		w.raw("input", b.Input)
	case wireToolResult:
		w.field("tool_use_id", b.ToolUseID)
		content := b.Content
		if content == nil {
			content = []WireBlock{}
		}
		w.field("content", content)
		if b.IsError != nil {
			w.field("is_error", *b.IsError)
		}
	}
	return w.bytes()
}

// WireMessage is one conversation turn; capable routes retain later system
// updates in message history.
type WireMessage struct {
	Role    string
	Content []WireBlock
}

// MarshalJSON writes `{role, content}`.
func (m WireMessage) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("role", m.Role)
	content := m.Content
	if content == nil {
		content = []WireBlock{}
	}
	w.field("content", content)
	return w.bytes()
}

// WireTool is one declared tool.
type WireTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	// DeferLoading delays tool availability until a tool_addition block activates it.
	DeferLoading bool
}

// MarshalJSON writes `{name, description, input_schema, defer_loading?}`.
func (t WireTool) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("name", t.Name)
	w.field("description", t.Description)
	schema := t.InputSchema
	if schema == nil {
		schema = json.RawMessage("null")
	}
	w.raw("input_schema", schema)
	if t.DeferLoading {
		w.field("defer_loading", true)
	}
	return w.bytes()
}

// WireRequest is the JSON body submitted to the resolved Messages endpoint.
type WireRequest struct {
	Model     string
	MaxTokens float64
	Messages  []WireMessage
	// System is the merged system prompt ("" = absent).
	System string
	// Thinking is "enabled" or "disabled".
	Thinking string
	// Effort is the output_config effort ("" = absent).
	Effort      string
	Temperature *float64
	// StopSequences (nil = absent).
	StopSequences []string
	// Tools (nil = absent).
	Tools []WireTool
}

// fieldNames lists the top-level keys this request sends, in order.
func (r WireRequest) fieldNames() []string {
	names := []string{"model", "stream", "messages", "max_tokens", "thinking"}
	if r.Effort != "" {
		names = append(names, "output_config")
	}
	if r.System != "" {
		names = append(names, "system")
	}
	if r.Temperature != nil {
		names = append(names, "temperature")
	}
	if r.StopSequences != nil {
		names = append(names, "stop_sequences")
	}
	if r.Tools != nil {
		names = append(names, "tools")
	}
	return names
}

// writer returns the ordered body writer, open for extension fields.
func (r WireRequest) writer() *objectWriter {
	w := newObjectWriter()
	w.field("model", r.Model)
	w.field("stream", true)
	messages := r.Messages
	if messages == nil {
		messages = []WireMessage{}
	}
	w.field("messages", messages)
	w.field("max_tokens", r.MaxTokens)
	thinking := newObjectWriter()
	thinking.field("type", r.Thinking)
	encoded, err := thinking.bytes()
	if err == nil {
		w.raw("thinking", encoded)
	}
	if r.Effort != "" {
		config := newObjectWriter()
		config.field("effort", r.Effort)
		if encoded, err := config.bytes(); err == nil {
			w.raw("output_config", encoded)
		}
	}
	if r.System != "" {
		w.field("system", r.System)
	}
	if r.Temperature != nil {
		w.field("temperature", *r.Temperature)
	}
	if r.StopSequences != nil {
		w.field("stop_sequences", r.StopSequences)
	}
	if r.Tools != nil {
		w.field("tools", r.Tools)
	}
	return w
}

// MarshalJSON writes the request body exactly as DSH's JSON.stringify does.
func (r WireRequest) MarshalJSON() ([]byte, error) { return r.writer().bytes() }

// usesToolChanges reports whether any message carries tool_addition / tool_removal.
func (r WireRequest) usesToolChanges() bool {
	for _, message := range r.Messages {
		for _, block := range message.Content {
			if block.Type == wireToolAdd || block.Type == wireToolRemove {
				return true
			}
		}
	}
	return false
}
