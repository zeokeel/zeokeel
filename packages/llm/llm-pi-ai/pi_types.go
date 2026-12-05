// Go-only (no DSH file): the subset of @earendil-works/pi-ai's data model the
// adapter and the Go protocol clients exchange — Model, Context, messages,
// content blocks, usage, and the assistant event stream. Field order of
// toJS mirrors the object literals pi-ai and DSH build, because the
// prefix-binding digest hashes their JSON.stringify image.

package llmpiai

import (
	"encoding/json"
	"strconv"
	"unicode/utf16"
)

// piCost is per-million-token pricing.
type piCost struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
}

// piImageResize is pi-ai `inputLimits.images.resize`.
type piImageResize struct {
	MaxWidth  *float64 `json:"maxWidth,omitempty"`
	MaxHeight *float64 `json:"maxHeight,omitempty"`
	MaxBytes  *float64 `json:"maxBytes,omitempty"`
}

type piInputLimits struct {
	Images *struct {
		Resize *piImageResize `json:"resize,omitempty"`
	} `json:"images,omitempty"`
}

// piModel is pi-ai `Model<Api>` (chat models only).
type piModel struct {
	ID            string
	Name          string
	API           string
	Provider      string
	BaseURL       string
	Reasoning     bool
	Input         []string
	Cost          piCost
	ContextWindow int
	MaxTokens     int
	// ThinkingLevelMap: nil = absent; a present key with a nil value is null.
	ThinkingLevelMap map[string]*string
	// Compat is the provider compat object (nil = absent).
	Compat      *jsObject
	Headers     map[string]string
	InputLimits *piInputLimits
}

func (m *piModel) hasInput(modality string) bool {
	for _, in := range m.Input {
		if in == modality {
			return true
		}
	}
	return false
}

// compatValue reads one compat field.
func (m *piModel) compatValue(field string) (any, bool) {
	if m.Compat == nil {
		return nil, false
	}
	return m.Compat.get(field)
}

// compatBool reads a boolean compat field (nil = absent or non-boolean).
func (m *piModel) compatBool(field string) *bool {
	v, ok := m.compatValue(field)
	if !ok {
		return nil
	}
	b, ok := v.(bool)
	if !ok {
		return nil
	}
	return &b
}

func (m *piModel) compatTrue(field string) bool {
	b := m.compatBool(field)
	return b != nil && *b
}

func (m *piModel) compatString(field string) string {
	v, _ := m.compatValue(field)
	s, _ := v.(string)
	return s
}

// clone returns a shallow copy with its own compat.
func (m *piModel) clone() *piModel {
	next := *m
	if m.Compat != nil {
		next.Compat = jsClone(m.Compat).(*jsObject)
	}
	return &next
}

// piModelJSON is the catalog wire shape of a model.
type piModelJSON struct {
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	API              string             `json:"api"`
	Provider         string             `json:"provider"`
	BaseURL          string             `json:"baseUrl"`
	Reasoning        bool               `json:"reasoning"`
	Input            []string           `json:"input"`
	Cost             piCost             `json:"cost"`
	ContextWindow    int                `json:"contextWindow"`
	MaxTokens        int                `json:"maxTokens"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap"`
	Compat           json.RawMessage    `json:"compat"`
	Headers          map[string]string  `json:"headers"`
	InputLimits      *piInputLimits     `json:"inputLimits"`
	Type             string             `json:"type"`
}

func (j piModelJSON) model() (*piModel, error) {
	m := &piModel{
		ID: j.ID, Name: j.Name, API: j.API, Provider: j.Provider, BaseURL: j.BaseURL,
		Reasoning: j.Reasoning, Input: j.Input, Cost: j.Cost, ContextWindow: j.ContextWindow,
		MaxTokens: j.MaxTokens, ThinkingLevelMap: j.ThinkingLevelMap, Headers: j.Headers,
		InputLimits: j.InputLimits,
	}
	if len(j.Compat) > 0 && string(j.Compat) != "null" {
		parsed, err := jsParse(j.Compat)
		if err != nil {
			return nil, err
		}
		if obj, ok := parsed.(*jsObject); ok {
			m.Compat = obj
		}
	}
	return m, nil
}

// piTool is pi-ai `Tool`.
type piTool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

func (t piTool) toJS() *jsObject {
	params, err := jsParse(t.Parameters)
	if err != nil || t.Parameters == nil {
		params = undefinedValue{}
	}
	return newJSObject().set("name", t.Name).set("description", t.Description).set("parameters", params)
}

// pi content block types.
const (
	piText     = "text"
	piThinking = "thinking"
	piImage    = "image"
	piToolCall = "toolCall"
)

// piContent is one pi-ai content block (TextContent | ThinkingContent |
// ImageContent | ToolCall).
type piContent struct {
	Type string
	// text
	Text          string
	TextSignature *string
	// thinking
	Thinking          string
	ThinkingSignature *string
	Redacted          *bool
	// image
	Data     string
	MimeType string
	// toolCall
	ID               string
	Name             string
	Arguments        *jsObject
	ThoughtSignature *string
	Namespace        *string
	// ArgumentsError is set on a completed tool call whose streamed arguments
	// did not parse (pi-ai `argumentsError`).
	ArgumentsError *string
	// partialJSON accumulates streamed tool arguments (pi-ai's internal
	// `partialJson`, deleted at toolcall_end).
	partialJSON string
}

func (c piContent) toJS() *jsObject {
	o := newJSObject().set("type", c.Type)
	switch c.Type {
	case piText:
		o.set("text", c.Text)
		if c.TextSignature != nil {
			o.set("textSignature", *c.TextSignature)
		}
	case piThinking:
		o.set("thinking", c.Thinking)
		if c.ThinkingSignature != nil {
			o.set("thinkingSignature", *c.ThinkingSignature)
		}
		if c.Redacted != nil {
			o.set("redacted", *c.Redacted)
		}
	case piImage:
		o.set("data", c.Data).set("mimeType", c.MimeType)
	case piToolCall:
		o.set("id", c.ID).set("name", c.Name)
		if c.Arguments != nil {
			o.set("arguments", c.Arguments)
		} else {
			o.set("arguments", newJSObject())
		}
		if c.ThoughtSignature != nil {
			o.set("thoughtSignature", *c.ThoughtSignature)
		}
		if c.Namespace != nil {
			o.set("namespace", *c.Namespace)
		}
	}
	return o
}

// piUsage is pi-ai `Usage`.
type piUsage struct {
	Input       int
	Output      int
	CacheRead   int
	CacheWrite  int
	TotalTokens int
	Cost        struct{ Input, Output, CacheRead, CacheWrite, Total float64 }
}

func (u piUsage) toJS() *jsObject {
	cost := newJSObject().set("input", u.Cost.Input).set("output", u.Cost.Output).
		set("cacheRead", u.Cost.CacheRead).set("cacheWrite", u.Cost.CacheWrite).set("total", u.Cost.Total)
	return newJSObject().set("input", float64(u.Input)).set("output", float64(u.Output)).
		set("cacheRead", float64(u.CacheRead)).set("cacheWrite", float64(u.CacheWrite)).
		set("totalTokens", float64(u.TotalTokens)).set("cost", cost)
}

// pi message roles.
const (
	roleUser       = "user"
	roleAssistant  = "assistant"
	roleToolResult = "toolResult"
	roleSystem     = "system"
)

// piMessage is one pi-ai message (UserMessage | AssistantMessage |
// ToolResultMessage | SystemMessage).
type piMessage struct {
	Role string
	// UserText is a user message whose content is a plain string (nil =
	// content is the Content block list).
	UserText *string
	Content  []piContent
	// toolResult
	ToolCallID string
	ToolName   string
	IsError    bool
	// system
	SystemText   string
	ToolsAdded   []piTool
	ToolsRemoved []string
	// assistant
	API                   string
	Provider              string
	Model                 string
	ResponseModel         *string
	ResponseID            *string
	ProviderThinkingLevel *string
	Usage                 piUsage
	StopReason            string
	ErrorMessage          *string
	Timestamp             int64
}

func (m *piMessage) toJS() *jsObject {
	o := newJSObject().set("role", m.Role)
	blocks := func() []any {
		out := make([]any, len(m.Content))
		for i, c := range m.Content {
			out[i] = c.toJS()
		}
		return out
	}
	switch m.Role {
	case roleUser:
		if m.UserText != nil {
			o.set("content", *m.UserText)
		} else {
			o.set("content", blocks())
		}
		o.set("timestamp", float64(m.Timestamp))
	case roleToolResult:
		o.set("toolCallId", m.ToolCallID).set("toolName", m.ToolName).set("content", blocks()).
			set("isError", m.IsError).set("timestamp", float64(m.Timestamp))
	case roleSystem:
		o.set("content", m.SystemText)
		if len(m.ToolsAdded) > 0 {
			tools := make([]any, len(m.ToolsAdded))
			for i, t := range m.ToolsAdded {
				tools[i] = t.toJS()
			}
			o.set("toolsAdded", tools)
		}
		if len(m.ToolsRemoved) > 0 {
			removed := make([]any, len(m.ToolsRemoved))
			for i, name := range m.ToolsRemoved {
				removed[i] = newJSObject().set("name", name)
			}
			o.set("toolsRemoved", removed)
		}
		o.set("timestamp", float64(m.Timestamp))
	case roleAssistant:
		o.set("content", blocks()).set("api", m.API).set("provider", m.Provider).set("model", m.Model)
		if m.ResponseModel != nil {
			o.set("responseModel", *m.ResponseModel)
		}
		if m.ResponseID != nil {
			o.set("responseId", *m.ResponseID)
		}
		if m.ProviderThinkingLevel != nil {
			o.set("providerThinkingLevel", *m.ProviderThinkingLevel)
		}
		o.set("usage", m.Usage.toJS()).set("stopReason", m.StopReason)
		if m.ErrorMessage != nil {
			o.set("errorMessage", *m.ErrorMessage)
		}
		o.set("timestamp", float64(m.Timestamp))
	}
	return o
}

// piContext is pi-ai `Context`.
type piContext struct {
	SystemPrompt *string
	Messages     []*piMessage
	Tools        []piTool
}

// piEvent is one pi-ai AssistantMessageEvent, reduced to what DSH reads.
type piEvent struct {
	// Type is start, text_start/_delta/_end, thinking_start/_delta/_end,
	// toolcall_start/_delta/_end, done or error.
	Type         string
	ContentIndex int
	Delta        string
	// Content is the completed text of a text_end / thinking_end.
	Content string
	// ToolID / ToolName are the partial tool call at toolcall_start.
	ToolID   string
	ToolName string
	// ToolCall is the completed call of a toolcall_end.
	ToolCall *piContent
	// Message is the final message of done / error.
	Message *piMessage
}

// jsLen is String.prototype.length (UTF-16 code units).
func jsLen(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// jsSlice is String.prototype.slice(0, n) by UTF-16 code units.
func jsSlice(s string, n int) string {
	units := utf16.Encode([]rune(s))
	if n >= len(units) {
		return s
	}
	return string(utf16.Decode(units[:n]))
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func intPtr(i int) *int       { return &i }

// utf16Units is the UTF-16 code-unit view of s (JS charCodeAt order).
func utf16Units(s string) []uint16 { return utf16.Encode([]rune(s)) }

// formatBase36 is Number.prototype.toString(36) of a uint32.
func formatBase36(v uint32) string { return strconv.FormatUint(uint64(v), 36) }
