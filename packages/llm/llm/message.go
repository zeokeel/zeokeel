// Port of DSH packages/llm/llm/src/message.ts.
//
// Message value types, content text extraction, identity, and construction
// helpers. Go has no Object.freeze: constructors return detached copies
// (content slices are cloned) and callers treat messages as immutable.

package llm

import (
	"encoding/json"
	"strings"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// Message roles.
const (
	RoleSystem    = "system"
	RoleDeveloper = "developer"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

// Message source kinds owned by dsh-llm.
const (
	SourceUser         = "user"
	SourceModel        = "model"
	SourceTool         = "tool"
	SourceSystemPrompt = "system-prompt"
)

// AssistantProviderMetadata is the provider/model identity and adapter-private
// replay data of an assistant message.
type AssistantProviderMetadata struct {
	Provider string
	Model    string
	// ReplayState is lossless-JSON adapter state (nil = absent); LlmRuntime
	// exposes it only to the adapter instance owning both routes.
	ReplayState json.RawMessage
}

// SystemPromptSectionState is one source's state within a system message.
type SystemPromptSectionState struct {
	Name        string `json:"name"`
	NoticeIndex []int  `json:"noticeIndex,omitempty"`
	// State is `active` or `retired`.
	State        string `json:"state"`
	Order        *int   `json:"order,omitempty"`
	ContentIndex *int   `json:"contentIndex,omitempty"`
}

// ContextSnapshotSection is one named contribution to a `snapshot` context.
type ContextSnapshotSection struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// MessageSource says where a message came from (DSH merge-extensible
// `MessageSource`), tagged by Kind:
//
//   - model: Provider, Model, ReplayState
//   - tool: CallID
//   - system-prompt: Complete, Reset, Sections
//
// Any other producer kind keeps its whole object in Raw.
type MessageSource struct {
	Kind        string
	Provider    string
	Model       string
	ReplayState json.RawMessage
	CallID      ToolCallID
	Complete    bool
	Reset       bool
	Sections    []SystemPromptSectionState
	Raw         json.RawMessage
}

// ModelSource builds a `model` source.
func ModelSource(meta AssistantProviderMetadata) MessageSource {
	return MessageSource{Kind: SourceModel, Provider: meta.Provider, Model: meta.Model, ReplayState: cloneRaw(meta.ReplayState)}
}

// Metadata returns the model source's provider metadata.
func (s MessageSource) Metadata() AssistantProviderMetadata {
	return AssistantProviderMetadata{Provider: s.Provider, Model: s.Model, ReplayState: s.ReplayState}
}

// MarshalJSON writes the source in DSH's literal field order.
func (s MessageSource) MarshalJSON() ([]byte, error) {
	switch s.Kind {
	case SourceModel, SourceTool, SourceSystemPrompt:
	default:
		// A user source keeps its optional fields (rpcId, clientTimeZone) in
		// Raw, as UnmarshalJSON decodes them.
		if s.Raw != nil {
			return cloneRaw(s.Raw), nil
		}
	}
	w := newObjectWriter()
	w.field("kind", s.Kind)
	switch s.Kind {
	case SourceModel:
		w.field("provider", s.Provider)
		w.field("model", s.Model)
		if s.ReplayState != nil {
			w.raw("replayState", s.ReplayState)
		}
	case SourceTool:
		w.field("callId", s.CallID)
	case SourceSystemPrompt:
		if s.Complete {
			w.field("complete", true)
		}
		if s.Reset {
			w.field("reset", true)
		}
		if s.Sections != nil {
			w.field("sections", s.Sections)
		}
	}
	return w.bytes()
}

// UnmarshalJSON reads a source; producer kinds this package does not own keep
// their object in Raw.
func (s *MessageSource) UnmarshalJSON(data []byte) error {
	fields, err := rawFields(data)
	if err != nil {
		return err
	}
	var source MessageSource
	if err := decodeField(fields, "kind", &source.Kind); err != nil {
		return err
	}
	switch source.Kind {
	case SourceUser:
		if len(fields) > 1 {
			source.Raw = cloneRaw(data)
		}
	case SourceModel:
		if err := decodeField(fields, "provider", &source.Provider); err != nil {
			return err
		}
		if err := decodeField(fields, "model", &source.Model); err != nil {
			return err
		}
		source.ReplayState = cloneRaw(fields["replayState"])
	case SourceTool:
		if err := decodeField(fields, "callId", &source.CallID); err != nil {
			return err
		}
	case SourceSystemPrompt:
		for key, target := range map[string]any{"complete": &source.Complete, "reset": &source.Reset, "sections": &source.Sections} {
			if raw, ok := fields[key]; ok {
				if err := json.Unmarshal(raw, target); err != nil {
					return err
				}
			}
		}
	default:
		source.Raw = cloneRaw(data)
	}
	*s = source
	return nil
}

// ContextForm values (producer-declared kind of injected information).
const (
	ContextFormInstructions = "instructions"
	ContextFormCatalog      = "catalog"
	ContextFormSnapshot     = "snapshot"
	ContextFormNotice       = "notice"
	ContextFormRelay        = "relay"
	ContextFormRecall       = "recall"
)

// ContextSummaryMaxChars bounds a `notice` summary (DSH
// CONTEXT_SUMMARY_MAX_CHARS, in UTF-16 code units).
const ContextSummaryMaxChars = 120

// BoundContextSummary bounds one `notice` summary, ellipsizing when it
// exceeds ContextSummaryMaxChars UTF-16 code units.
func BoundContextSummary(summary string) string {
	units := utf16.Encode([]rune(summary))
	if len(units) <= ContextSummaryMaxChars {
		return summary
	}
	return string(utf16.Decode(units[:ContextSummaryMaxChars-1])) + "…"
}

// Message is one persisted conversation message, discriminated by Role (DSH
// `Message`). A request-only user input (DSH `RequestUserInput`) is a user
// message with an empty ID and a zero Source.
type Message struct {
	Role    string
	ID      MessageID
	Content []ContentBlock
	Source  MessageSource
	// ToolCallID is the call a tool-role message answers.
	ToolCallID ToolCallID
	// IsError (tool role) reports whether the invocation failed; nil = absent.
	IsError *bool
}

// IsRequestInput reports whether the message is an identity-free request
// user input.
func (m Message) IsRequestInput() bool { return m.ID == "" && m.Source.Kind == "" }

// MarshalJSON writes `{role, id, content, source, toolCallId?, isError?}`;
// a request input omits id and source.
func (m Message) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("role", m.Role)
	if !m.IsRequestInput() {
		w.field("id", m.ID)
	}
	content := m.Content
	if content == nil {
		content = []ContentBlock{}
	}
	w.field("content", content)
	if !m.IsRequestInput() {
		w.field("source", m.Source)
	}
	if m.Role == RoleTool {
		w.field("toolCallId", m.ToolCallID)
		if m.IsError != nil {
			w.field("isError", *m.IsError)
		}
	}
	return w.bytes()
}

// UnmarshalJSON reads one message.
func (m *Message) UnmarshalJSON(data []byte) error {
	var wire struct {
		Role       string         `json:"role"`
		ID         MessageID      `json:"id"`
		Content    []ContentBlock `json:"content"`
		Source     *MessageSource `json:"source"`
		ToolCallID ToolCallID     `json:"toolCallId"`
		IsError    *bool          `json:"isError"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*m = Message{Role: wire.Role, ID: wire.ID, Content: wire.Content, ToolCallID: wire.ToolCallID, IsError: wire.IsError}
	if wire.Source != nil {
		m.Source = *wire.Source
	}
	return nil
}

// Clone returns a detached copy (DSH freezeMessage's structuredClone).
func (m Message) Clone() Message {
	m.Content = cloneContent(m.Content)
	m.Source.ReplayState = cloneRaw(m.Source.ReplayState)
	m.Source.Raw = cloneRaw(m.Source.Raw)
	if m.Source.Sections != nil {
		// Keep an empty list present: `sections: []` differs from an absent list.
		m.Source.Sections = append(make([]SystemPromptSectionState, 0, len(m.Source.Sections)), m.Source.Sections...)
	}
	if m.IsError != nil {
		value := *m.IsError
		m.IsError = &value
	}
	return m
}

func cloneContent(content []ContentBlock) []ContentBlock {
	if content == nil {
		return nil
	}
	out := make([]ContentBlock, len(content))
	for i, block := range content {
		if block.Image != nil {
			image := *block.Image
			block.Image = &image
		}
		if block.File != nil {
			file := *block.File
			block.File = &file
		}
		block.Raw = cloneRaw(block.Raw)
		out[i] = block
	}
	return out
}

// FreezeMessage detaches a message whose identity already exists.
func FreezeMessage(message Message) Message { return message.Clone() }

// newMessageID mints a fresh stable identity.
var newMessageID = func() MessageID { return MessageID(crypto.RandomUUID()) }

// CreateMessage creates one identified, detached message from its role,
// content, and source (any ID on input is replaced).
func CreateMessage(input Message) Message {
	message := input.Clone()
	message.ID = newMessageID()
	return message
}

// CreateDeveloperMessage creates an identified developer message.
func CreateDeveloperMessage(content []ContentBlock, source MessageSource) Message {
	return CreateMessage(Message{Role: RoleDeveloper, Content: content, Source: source})
}

// CreateUserMessage creates an identified user-role message.
func CreateUserMessage(content []ContentBlock, source MessageSource) Message {
	return CreateMessage(Message{Role: RoleUser, Content: content, Source: source})
}

// CreateAssistantMessage creates an identified model-produced assistant
// message with a fixed `model` source kind.
func CreateAssistantMessage(content []ContentBlock, source AssistantProviderMetadata) Message {
	return CreateMessage(Message{Role: RoleAssistant, Content: content, Source: ModelSource(source)})
}

// CreateSystemMessage creates a system message holding a rendered prompt;
// "" records "no system prompt".
func CreateSystemMessage(text string) Message {
	content := []ContentBlock{}
	if text != "" {
		content = []ContentBlock{TextBlock(text)}
	}
	return CreateMessage(Message{Role: RoleSystem, Content: content, Source: MessageSource{Kind: SourceSystemPrompt}})
}

// ToolResultMessageInput is the input whose acceptance creates one
// tool-result message.
type ToolResultMessageInput struct {
	CallID  ToolCallID
	Content []ContentBlock
	IsError bool
}

// CreateToolResultMessage creates one identified tool-result message.
func CreateToolResultMessage(input ToolResultMessageInput) Message {
	isError := input.IsError
	return CreateMessage(Message{
		Role: RoleTool, Source: MessageSource{Kind: SourceTool, CallID: input.CallID},
		ToolCallID: input.CallID, Content: input.Content, IsError: &isError,
	})
}

// ExtractTextOptions are the optional text-extraction settings.
type ExtractTextOptions struct {
	Separator string
	// Trim trims each text block and omits blocks left empty.
	Trim bool
}

// ExtractTextContent joins only text blocks in content order.
func ExtractTextContent(content []ContentBlock, options ...ExtractTextOptions) string {
	var option ExtractTextOptions
	if len(options) > 0 {
		option = options[0]
	}
	texts := []string{}
	for _, block := range content {
		if block.Type != BlockText {
			continue
		}
		text := block.Text
		if option.Trim {
			text = strings.TrimFunc(text, isJSWhitespace)
			if text == "" {
				continue
			}
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, option.Separator)
}

// isJSWhitespace is ECMAScript WhiteSpace plus LineTerminator (the set
// String.prototype.trim removes and /\s/ matches).
func isJSWhitespace(r rune) bool {
	switch r {
	case 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x20, 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}
