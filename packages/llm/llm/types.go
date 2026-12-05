// Port of DSH packages/llm/llm/src/types.ts.
//
// Canonical provider-neutral message and streaming vocabulary for the loop,
// session log, and plugins. Adapters alone translate provider wire messages.
// DSH's merge-extensible unions (content blocks, finish reasons) are Go
// structs tagged by Type/Kind; an unknown tag decoded from JSON keeps its
// object verbatim in Raw so it round-trips.

package llm

import (
	"context"
	"encoding/json"
	"fmt"

	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// Event names declared by the service (DSH `declare module` Events).
const (
	// EventAdaptersUpdated is the payload-free provider-topology notification
	// (`llm/adapters-updated`, emit).
	EventAdaptersUpdated = "llm/adapters-updated"
	// EventModelsUpdated carries the provider route whose model catalog
	// changed (`llm/models-updated`, emit).
	EventModelsUpdated = "llm/models-updated"
	// EventStream is the waterfall around every streaming model call
	// (`llm/stream`). Listener args are [*GenerateOptions]; the listener
	// returns a ChunkStream, calling next.Next() to reach the adapter.
	EventStream = "llm/stream"
)

// RemoteErrorModelDiscoveryRejected is the Remote error code a refused draft
// interrogation raises; details are {settingsNs, baseURL?}.
const RemoteErrorModelDiscoveryRejected = "llm/model-discovery-rejected"

// LlmFailure holds serializable provider or transport failure facts; policy
// decides whether they are retryable.
type LlmFailure struct {
	// Message is the human-readable provider or transport failure.
	Message string `json:"message"`
	// Code is the stable provider-neutral machine-routing code.
	Code string `json:"code"`
	// Status is the HTTP status returned by the provider, when available.
	Status *int `json:"status,omitempty"`
	// ProviderRetryAfterMs is the provider-requested delay, when valid.
	ProviderRetryAfterMs *float64 `json:"providerRetryAfterMs,omitempty"`
	// RequestID is the opaque provider-issued request id ("" = absent).
	RequestID ProviderRequestID `json:"requestId,omitempty"`
	// OffloadImages, with code IMAGE_OFFLOAD_REQUIRED, counts how many more of
	// the oldest retained image occurrences must be offloaded.
	OffloadImages *int `json:"offloadImages,omitempty"`
}

// ContentBlockType is the block `type` tag vocabulary.
type ContentBlockType = string

// Core content block types.
const (
	BlockText         ContentBlockType = "text"
	BlockReasoning    ContentBlockType = "reasoning"
	BlockImage        ContentBlockType = "image"
	BlockFile         ContentBlockType = "file"
	BlockToolCall     ContentBlockType = "tool-call"
	BlockToolAddition ContentBlockType = "tool-addition"
	BlockToolRemoval  ContentBlockType = "tool-removal"
)

// ContentBlock is one content block (DSH `ContentBlock` union): switch on
// Type and fall through unknowns.
//
//   - text / reasoning: Text
//   - image: Image (+ Offloaded)
//   - file: File
//   - tool-call: ID, Name, Arguments (raw JSON string as produced by the model)
//   - tool-addition / tool-removal: ToolName
//
// A plugin-defined block keeps its whole JSON object in Raw.
type ContentBlock struct {
	Type      ContentBlockType
	Text      string
	Image     *ImageAttachmentRef
	Offloaded bool
	File      *FileAttachmentRef
	ID        ToolCallID
	Name      string
	Arguments string
	ToolName  string
	// Raw is the verbatim object of a block whose Type this package does not
	// know; it is what MarshalJSON writes for such a block.
	Raw json.RawMessage
}

// TextBlock builds a `text` block.
func TextBlock(text string) ContentBlock { return ContentBlock{Type: BlockText, Text: text} }

// ReasoningBlock builds a `reasoning` block.
func ReasoningBlock(text string) ContentBlock {
	return ContentBlock{Type: BlockReasoning, Text: text}
}

// ImageBlock builds an `image` block.
func ImageBlock(ref ImageAttachmentRef) ContentBlock {
	return ContentBlock{Type: BlockImage, Image: &ref}
}

// FileBlock builds a `file` block.
func FileBlock(ref FileAttachmentRef) ContentBlock {
	return ContentBlock{Type: BlockFile, File: &ref}
}

// ToolCallBlock builds a `tool-call` block.
func ToolCallBlock(id ToolCallID, name, arguments string) ContentBlock {
	return ContentBlock{Type: BlockToolCall, ID: id, Name: name, Arguments: arguments}
}

// ToolAdditionBlock builds a `tool-addition` block.
func ToolAdditionBlock(toolName string) ContentBlock {
	return ContentBlock{Type: BlockToolAddition, ToolName: toolName}
}

// ToolRemovalBlock builds a `tool-removal` block.
func ToolRemovalBlock(toolName string) ContentBlock {
	return ContentBlock{Type: BlockToolRemoval, ToolName: toolName}
}

// MarshalJSON writes the block with DSH's field order.
func (b ContentBlock) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	switch b.Type {
	case BlockText, BlockReasoning:
		w.field("type", b.Type)
		w.field("text", b.Text)
	case BlockImage:
		w.field("type", b.Type)
		w.field("attachment", b.Image)
		if b.Offloaded {
			w.field("offloaded", true)
		}
	case BlockFile:
		w.field("type", b.Type)
		w.field("attachment", b.File)
	case BlockToolCall:
		w.field("type", b.Type)
		w.field("id", b.ID)
		w.field("name", b.Name)
		w.field("arguments", b.Arguments)
	case BlockToolAddition, BlockToolRemoval:
		w.field("type", b.Type)
		w.field("toolName", b.ToolName)
	default:
		if b.Raw != nil {
			return cloneRaw(b.Raw), nil
		}
		w.field("type", b.Type)
	}
	return w.bytes()
}

// UnmarshalJSON reads one block; an unknown type keeps its object in Raw.
func (b *ContentBlock) UnmarshalJSON(data []byte) error {
	fields, err := rawFields(data)
	if err != nil {
		return err
	}
	var block ContentBlock
	if err := decodeField(fields, "type", &block.Type); err != nil {
		return err
	}
	switch block.Type {
	case BlockText, BlockReasoning:
		err = decodeField(fields, "text", &block.Text)
	case BlockImage:
		err = decodeField(fields, "attachment", &block.Image)
		if err == nil {
			err = decodeField(fields, "offloaded", &block.Offloaded)
		}
	case BlockFile:
		err = decodeField(fields, "attachment", &block.File)
	case BlockToolCall:
		for key, target := range map[string]any{"id": &block.ID, "name": &block.Name, "arguments": &block.Arguments} {
			if err == nil {
				if raw, ok := fields[key]; ok {
					err = json.Unmarshal(raw, target)
				}
			}
		}
	case BlockToolAddition, BlockToolRemoval:
		err = decodeField(fields, "toolName", &block.ToolName)
	default:
		block.Raw = cloneRaw(data)
	}
	if err != nil {
		return err
	}
	*b = block
	return nil
}

// FinishKind is the finish-reason `kind` vocabulary.
type FinishKind = string

// Core finish kinds.
const (
	FinishStop      FinishKind = "stop"
	FinishToolCalls FinishKind = "tool-calls"
	FinishMaxTokens FinishKind = "max-tokens"
	FinishAborted   FinishKind = "aborted"
	FinishError     FinishKind = "error"
)

// FinishReason says why a model response stopped (DSH `FinishReason`):
// `aborted` and `error` carry Failure. Adapter-specific kinds decoded from
// JSON keep their object in Raw.
type FinishReason struct {
	Kind    FinishKind
	Failure *LlmFailure
	Raw     json.RawMessage
}

// MarshalJSON writes `{kind, failure?}`.
func (r FinishReason) MarshalJSON() ([]byte, error) {
	switch r.Kind {
	case FinishStop, FinishToolCalls, FinishMaxTokens, FinishAborted, FinishError:
	default:
		if r.Raw != nil {
			return cloneRaw(r.Raw), nil
		}
	}
	w := newObjectWriter()
	w.field("kind", r.Kind)
	if r.Failure != nil {
		w.field("failure", r.Failure)
	}
	return w.bytes()
}

// UnmarshalJSON reads one finish reason.
func (r *FinishReason) UnmarshalJSON(data []byte) error {
	fields, err := rawFields(data)
	if err != nil {
		return err
	}
	var reason FinishReason
	if err := decodeField(fields, "kind", &reason.Kind); err != nil {
		return err
	}
	if err := decodeField(fields, "failure", &reason.Failure); err != nil {
		return err
	}
	switch reason.Kind {
	case FinishStop, FinishToolCalls, FinishMaxTokens, FinishAborted, FinishError:
	default:
		reason.Raw = cloneRaw(data)
	}
	*r = reason
	return nil
}

// TokenUsage is token accounting for one model call. Counts are DISJOINT:
// InputTokens is uncached input only; cached input is CacheReadTokens /
// CacheWriteTokens.
type TokenUsage struct {
	InputTokens      int  `json:"inputTokens"`
	OutputTokens     int  `json:"outputTokens"`
	TotalTokens      *int `json:"totalTokens,omitempty"`
	CacheReadTokens  *int `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens *int `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  *int `json:"reasoningTokens,omitempty"`
}

// LlmImageRequestPrice is the request price of one ordered image occurrence.
type LlmImageRequestPrice struct {
	// VisualTokens are provider visual tokens; 0 when only text represents
	// the occurrence.
	VisualTokens int `json:"visualTokens"`
	// Text is the model-visible text sent for this occurrence.
	Text string `json:"text"`
}

// LlmImageRequestPricing is provider-side request-image pricing for one exact
// model route. Implementations must not perform I/O.
type LlmImageRequestPricing interface {
	// PriceImages prices every image occurrence (image blocks in request
	// order); the result aligns by index.
	PriceImages(images []ContentBlock) []LlmImageRequestPrice
}

// LlmProviderInfo is display metadata for one registered provider route.
type LlmProviderInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ModelModality is a provider model modality (`text`, `image`).
type ModelModality = string

// Core modalities.
const (
	ModalityText  ModelModality = "text"
	ModalityImage ModelModality = "image"
)

// LlmNativeAuth is authentication a provider route performs without a
// credential reference in its profile.
type LlmNativeAuth struct {
	Env   []string `json:"env"`
	OAuth bool     `json:"oauth"`
}

// LlmConfigurableProvider is one provider route an adapter plugin can
// activate through configuration, registered or dormant.
type LlmConfigurableProvider struct {
	Provider     string   `json:"provider"`
	DisplayName  string   `json:"displayName"`
	SettingsNs   string   `json:"settingsNs"`
	SettingsPath []string `json:"settingsPath"`
	// Declared: nil = the adapter draws no such distinction.
	Declared       *bool          `json:"declared,omitempty"`
	DefaultBaseURL string         `json:"defaultBaseURL,omitempty"`
	BaseURLEnv     []string       `json:"baseURLEnv,omitempty"`
	NativeAuth     *LlmNativeAuth `json:"nativeAuth,omitempty"`
	Error          string         `json:"error,omitempty"`
}

// LlmModelDiscoveryRequest is one interrogation of a provider endpoint that
// configuration has not stored yet.
type LlmModelDiscoveryRequest struct {
	Provider string `json:"provider,omitempty"`
	BaseURL  string `json:"baseURL,omitempty"`
	API      string `json:"api,omitempty"`
	APIKey   string `json:"apiKey,omitempty"`
}

// LlmDiscoveredModel is one model an endpoint reports about itself.
type LlmDiscoveredModel struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	ContextWindow *int64 `json:"contextWindow,omitempty"`
	MaxTokens     *int64 `json:"maxTokens,omitempty"`
	// InputModalities: nil = unknown; a non-nil empty list is written as [].
	InputModalities []ModelModality `json:"inputModalities,omitempty"`
}

// MarshalJSON keeps a present-but-empty modality list.
func (m LlmDiscoveredModel) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("id", m.ID)
	if m.Name != "" {
		w.field("name", m.Name)
	}
	if m.ContextWindow != nil {
		w.field("contextWindow", *m.ContextWindow)
	}
	if m.MaxTokens != nil {
		w.field("maxTokens", *m.MaxTokens)
	}
	if m.InputModalities != nil {
		w.field("inputModalities", m.InputModalities)
	}
	return w.bytes()
}

// LlmModelBadgeTone is the emphasis of a model badge.
type LlmModelBadgeTone = string

// LlmModelBadge is a short provider-authored label beside a model name.
type LlmModelBadge struct {
	Text packagemanifest.LocalizedText `json:"text"`
	Tone LlmModelBadgeTone             `json:"tone"`
}

// LlmModelInfo is one adapter-discovered model; catalog membership is
// advisory, not request validation.
type LlmModelInfo struct {
	Provider    string `json:"provider"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// InputModalities: nil = unknown; an explicit list without `image` is
	// negative capability.
	InputModalities []ModelModality `json:"inputModalities,omitempty"`
	Badge           *LlmModelBadge  `json:"badge,omitempty"`
}

// LlmModelContext is provider-owned context capacity for one exact route.
type LlmModelContext struct {
	ContextWindow int `json:"contextWindow"`
}

// LlmImageRequestBudget is the request-image budget one image-capable route
// enforces; nil limits are unbounded.
type LlmImageRequestBudget struct {
	// Representation is `raw` or `base64`.
	Representation string `json:"representation"`
	MaxBytes       *int64 `json:"maxBytes,omitempty"`
	MaxImages      *int64 `json:"maxImages,omitempty"`
	ByteQuantum    *int64 `json:"byteQuantum,omitempty"`
	CountQuantum   *int64 `json:"countQuantum,omitempty"`
}

// LlmReasoningEffortInfo is display metadata for one adapter-owned effort.
type LlmReasoningEffortInfo struct {
	ID          ReasoningEffortID `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
}

// LlmModelReasoningInfo lists the selectable efforts of one exact route,
// least to greatest.
type LlmModelReasoningInfo struct {
	Efforts       []LlmReasoningEffortInfo `json:"efforts"`
	DefaultEffort ReasoningEffortID        `json:"defaultEffort,omitempty"`
}

// SystemPromptUpdate values (`in-history`).
const SystemPromptUpdateInHistory = "in-history"

// ToolUpdate values.
const (
	ToolUpdateInHistory    = "in-history"
	ToolUpdateAdditionOnly = "addition-only"
)

// LlmResolvedModelInfo is exact-route model metadata resolved by its owning
// adapter.
type LlmResolvedModelInfo struct {
	LlmModelInfo
	Context          *LlmModelContext       `json:"context,omitempty"`
	DefaultMaxTokens *int                   `json:"defaultMaxTokens,omitempty"`
	Reasoning        *LlmModelReasoningInfo `json:"reasoning,omitempty"`
	// SystemPromptUpdate is "" (only a leading system message is read) or
	// `in-history`.
	SystemPromptUpdate string `json:"systemPromptUpdate,omitempty"`
	// ToolUpdate is "", `in-history`, or `addition-only`.
	ToolUpdate string `json:"toolUpdate,omitempty"`
}

// ReplayEnvelope is adapter-private lossless-JSON state for replaying a
// successful response. Blocks nil = absent; a non-nil slice (even empty) is
// present and aligns with the emitted blocks.
type ReplayEnvelope struct {
	Response json.RawMessage
	Blocks   []json.RawMessage
}

// MarshalJSON writes `{response, blocks?}`.
func (e ReplayEnvelope) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	if e.Response != nil {
		w.raw("response", e.Response)
	}
	if e.Blocks != nil {
		w.field("blocks", e.Blocks)
	}
	return w.bytes()
}

// UnmarshalJSON reads an envelope, keeping a present empty blocks list.
func (e *ReplayEnvelope) UnmarshalJSON(data []byte) error {
	fields, err := rawFields(data)
	if err != nil {
		return err
	}
	envelope := ReplayEnvelope{Response: cloneRaw(fields["response"])}
	if raw, ok := fields["blocks"]; ok {
		envelope.Blocks = []json.RawMessage{}
		if err := json.Unmarshal(raw, &envelope.Blocks); err != nil {
			return err
		}
		if envelope.Blocks == nil {
			envelope.Blocks = []json.RawMessage{}
		}
	}
	*e = envelope
	return nil
}

// StreamChunk types.
const (
	ChunkBlockStart     = "block-start"
	ChunkTextDelta      = "text-delta"
	ChunkReasoningDelta = "reasoning-delta"
	ChunkToolCallDelta  = "tool-call-delta"
	ChunkBlockEnd       = "block-end"
	ChunkUsage          = "usage"
	ChunkFinish         = "finish"
)

// StreamChunk is the raw streaming protocol emitted by adapters (DSH
// `StreamChunk` union), tagged by Type:
//
//   - block-start: Index, BlockType
//   - text-delta / reasoning-delta: Index, Text
//   - tool-call-delta: Index, ID, Name (nil = absent), ArgumentsDelta
//   - block-end: Index, Block
//   - usage: Usage
//   - finish: Reason, ReplayState
type StreamChunk struct {
	Type           string
	Index          int
	BlockType      ContentBlockType
	Text           string
	ID             ToolCallID
	Name           *string
	ArgumentsDelta string
	Block          *ContentBlock
	Usage          *TokenUsage
	Reason         *FinishReason
	ReplayState    *ReplayEnvelope
}

// BlockStartChunk builds a `block-start` chunk.
func BlockStartChunk(index int, blockType ContentBlockType) StreamChunk {
	return StreamChunk{Type: ChunkBlockStart, Index: index, BlockType: blockType}
}

// TextDeltaChunk builds a `text-delta` chunk.
func TextDeltaChunk(index int, text string) StreamChunk {
	return StreamChunk{Type: ChunkTextDelta, Index: index, Text: text}
}

// ReasoningDeltaChunk builds a `reasoning-delta` chunk.
func ReasoningDeltaChunk(index int, text string) StreamChunk {
	return StreamChunk{Type: ChunkReasoningDelta, Index: index, Text: text}
}

// ToolCallDeltaChunk builds a `tool-call-delta` chunk; name nil = absent.
func ToolCallDeltaChunk(index int, id ToolCallID, name *string, argumentsDelta string) StreamChunk {
	return StreamChunk{Type: ChunkToolCallDelta, Index: index, ID: id, Name: name, ArgumentsDelta: argumentsDelta}
}

// BlockEndChunk builds a `block-end` chunk.
func BlockEndChunk(index int, block ContentBlock) StreamChunk {
	return StreamChunk{Type: ChunkBlockEnd, Index: index, Block: &block}
}

// UsageChunk builds a `usage` chunk.
func UsageChunk(usage TokenUsage) StreamChunk {
	return StreamChunk{Type: ChunkUsage, Usage: &usage}
}

// FinishChunk builds a `finish` chunk; replay may be nil.
func FinishChunk(reason FinishReason, replay *ReplayEnvelope) StreamChunk {
	return StreamChunk{Type: ChunkFinish, Reason: &reason, ReplayState: replay}
}

// MarshalJSON writes the chunk with DSH's field order.
func (c StreamChunk) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("type", c.Type)
	switch c.Type {
	case ChunkBlockStart:
		w.field("index", c.Index)
		w.field("blockType", c.BlockType)
	case ChunkTextDelta, ChunkReasoningDelta:
		w.field("index", c.Index)
		w.field("text", c.Text)
	case ChunkToolCallDelta:
		w.field("index", c.Index)
		w.field("id", c.ID)
		if c.Name != nil {
			w.field("name", *c.Name)
		}
		w.field("argumentsDelta", c.ArgumentsDelta)
	case ChunkBlockEnd:
		w.field("index", c.Index)
		w.field("block", c.Block)
	case ChunkUsage:
		w.field("usage", c.Usage)
	case ChunkFinish:
		w.field("reason", c.Reason)
		if c.ReplayState != nil {
			w.field("replayState", c.ReplayState)
		}
	default:
		return nil, fmt.Errorf("unreachable variant in StreamChunk.MarshalJSON: %q", c.Type)
	}
	return w.bytes()
}

// UnmarshalJSON reads one chunk.
func (c *StreamChunk) UnmarshalJSON(data []byte) error {
	fields, err := rawFields(data)
	if err != nil {
		return err
	}
	var chunk StreamChunk
	steps := []struct {
		key    string
		target any
	}{
		{"type", &chunk.Type}, {"index", &chunk.Index}, {"blockType", &chunk.BlockType}, {"text", &chunk.Text},
		{"id", &chunk.ID}, {"name", &chunk.Name}, {"argumentsDelta", &chunk.ArgumentsDelta}, {"block", &chunk.Block},
		{"usage", &chunk.Usage}, {"reason", &chunk.Reason}, {"replayState", &chunk.ReplayState},
	}
	for _, step := range steps {
		if raw, ok := fields[step.key]; ok {
			if err := json.Unmarshal(raw, step.target); err != nil {
				return fmt.Errorf("stream chunk %s: %w", step.key, err)
			}
		}
	}
	*c = chunk
	return nil
}

// ToolSchema is the JSON-schema description of a tool, as sent to the model.
type ToolSchema struct {
	// DeferLoading requests deferred loading of the definition (Anthropic
	// defer_loading terminology).
	DeferLoading bool   `json:"deferLoading,omitempty"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	// Parameters is the JSON Schema object for the arguments, verbatim.
	Parameters json.RawMessage `json:"parameters"`
}

// ToolHistoryUpdate is one developer message of a ToolHistory.
type ToolHistoryUpdate struct {
	MessageID MessageID    `json:"messageId"`
	Additions []ToolSchema `json:"additions"`
}

// ToolHistory holds logged tool declarations and update identities since the
// last declaration reset.
type ToolHistory struct {
	Tools   []ToolSchema        `json:"tools"`
	Updates []ToolHistoryUpdate `json:"updates"`
}

// GenerateOptions is a single model request, fully assembled. Optional DSH
// fields are nil pointers / nil slices / empty strings when absent.
type GenerateOptions struct {
	// Provider is the registered route selecting the adapter instance.
	Provider string
	Model    string
	// ReasoningEffort is the adapter-owned effort ("" = omitted).
	ReasoningEffort ReasoningEffortID
	// Messages are the ordered conversation messages exactly as the provider
	// sees them; a request-only user input is a user Message with no ID.
	Messages []Message
	// System is the one-shot system prompt (nil = absent).
	System *string
	// Tools are the tool schemas (nil = absent).
	Tools []ToolSchema
	// ToolHistory is the session-folded tool history used for route projection.
	ToolHistory *ToolHistory
	Temperature *float64
	MaxTokens   *int
	// Stop sequences (nil = absent).
	Stop []string
	// Signal cancels the request (DSH AbortSignal); nil = never.
	Signal context.Context
	// SessionID is the loop-stamped session identity ("" = absent).
	SessionID string
	// Purpose classifies an auxiliary model call ("" = ordinary).
	Purpose string
}

// CallConfig projects the request's call-config fields.
func (o *GenerateOptions) CallConfig() LlmCallConfig {
	return LlmCallConfig{
		Provider: o.Provider, Model: o.Model,
		LlmCallControls: LlmCallControls{ReasoningEffort: o.ReasoningEffort, Temperature: o.Temperature, MaxTokens: o.MaxTokens, Stop: o.Stop},
	}
}

// withCallConfig returns a shallow copy carrying config's fields.
func (o *GenerateOptions) withCallConfig(config LlmCallConfig) *GenerateOptions {
	next := *o
	next.Provider, next.Model = config.Provider, config.Model
	next.ReasoningEffort, next.Temperature, next.MaxTokens, next.Stop = config.ReasoningEffort, config.Temperature, config.MaxTokens, config.Stop
	return &next
}

// signal returns the request's cancellation context.
func (o *GenerateOptions) signal() context.Context {
	if o.Signal == nil {
		return context.Background()
	}
	return o.Signal
}
