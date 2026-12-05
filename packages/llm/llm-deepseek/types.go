// Port of DSH packages/llm/llm-deepseek/src/types.ts.
//
// Model catalog and request-local dependencies for DeepSeek Messages.

package llmdeepseek

import (
	"context"
	"encoding/json"
	"fmt"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// PixelBudget is a catalog `imagePixelBudget`: a total-pixel budget, or the
// 512-by-512 `low` preset.
type PixelBudget struct {
	Low    bool
	Pixels float64
}

// MarshalJSON writes `"low"` or the number.
func (b PixelBudget) MarshalJSON() ([]byte, error) {
	if b.Low {
		return []byte(`"low"`), nil
	}
	return json.Marshal(b.Pixels)
}

// DeepSeekCatalogModel is one optional model entry advertised by the
// direct-fetch adapter. Numbers are JavaScript numbers (float64) so the
// resolver judges integer bounds exactly as DSH does.
type DeepSeekCatalogModel struct {
	// ID is the wire model id accepted by the configured endpoint.
	ID string
	// Name is the selector label; defaults to ID (nil = absent).
	Name *string
	// Description is an optional selector detail (nil = absent).
	Description *string
	// ContextWindow is the known combined request/response context capacity.
	ContextWindow *float64
	// MaxTokens is the per-request output cap for this model.
	MaxTokens *float64
	// InputModalities are the accepted request modalities; nil is text-only.
	InputModalities []llm.ModelModality
	// ImagePixelBudget replaces the published token-grid projection.
	ImagePixelBudget *PixelBudget
	// ImageTargetBytes is the encoded-byte target for one request preview.
	ImageTargetBytes *float64
	// SystemPromptUpdate is "in-history" or "" (absent).
	SystemPromptUpdate string
	// ToolUpdate is "addition-only", "in-history", or "" (absent).
	ToolUpdate string

	// Retired fields a raw configuration still carried (Go-only markers of
	// DSH's `Object.hasOwn(model, 'imageDetail')` / `'imageMaxBytes' in model`).
	legacyImageDetail   bool
	legacyImageMaxBytes bool
}

// Clone returns a detached copy.
func (m DeepSeekCatalogModel) Clone() DeepSeekCatalogModel {
	clone := m
	if m.InputModalities != nil {
		clone.InputModalities = append([]llm.ModelModality{}, m.InputModalities...)
	}
	if m.Name != nil {
		clone.Name = ptr(*m.Name)
	}
	if m.Description != nil {
		clone.Description = ptr(*m.Description)
	}
	if m.ContextWindow != nil {
		clone.ContextWindow = ptr(*m.ContextWindow)
	}
	if m.MaxTokens != nil {
		clone.MaxTokens = ptr(*m.MaxTokens)
	}
	if m.ImagePixelBudget != nil {
		clone.ImagePixelBudget = ptr(*m.ImagePixelBudget)
	}
	if m.ImageTargetBytes != nil {
		clone.ImageTargetBytes = ptr(*m.ImageTargetBytes)
	}
	return clone
}

// MarshalJSON writes the entry in the key order DSH's resolver builds.
func (m DeepSeekCatalogModel) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("id", m.ID)
	if m.Name != nil {
		w.field("name", *m.Name)
	}
	if m.Description != nil {
		w.field("description", *m.Description)
	}
	if m.ContextWindow != nil {
		w.field("contextWindow", *m.ContextWindow)
	}
	if m.MaxTokens != nil {
		w.field("maxTokens", *m.MaxTokens)
	}
	if m.SystemPromptUpdate != "" {
		w.field("systemPromptUpdate", m.SystemPromptUpdate)
	}
	if m.ToolUpdate != "" {
		w.field("toolUpdate", m.ToolUpdate)
	}
	if m.InputModalities != nil {
		w.field("inputModalities", m.InputModalities)
	}
	if m.ImagePixelBudget != nil {
		w.field("imagePixelBudget", m.ImagePixelBudget)
	}
	if m.ImageTargetBytes != nil {
		w.field("imageTargetBytes", *m.ImageTargetBytes)
	}
	return w.bytes()
}

// UnmarshalJSON reads one entry from configuration JSON.
func (m *DeepSeekCatalogModel) UnmarshalJSON(data []byte) error {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	model, err := CatalogModelFromValue(raw)
	if err != nil {
		return err
	}
	*m = model
	return nil
}

// CatalogModelFromValue decodes one configuration entry (a JSON-shaped
// object). Type mismatches fail; bounds are judged by ResolveAdapterOptions.
func CatalogModelFromValue(value any) (DeepSeekCatalogModel, error) {
	// A catalog entry may be an ordered object (the schema default and an
	// ordered config both carry one, D12); this function only reads members.
	fields, ok := sf.Members(value)
	if !ok {
		return DeepSeekCatalogModel{}, fmt.Errorf("llm-deepseek: catalog model must be an object")
	}
	var model DeepSeekCatalogModel
	str := func(key string) (*string, error) {
		raw, present := fields[key]
		if !present || raw == nil {
			return nil, nil
		}
		text, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("llm-deepseek: catalog model %s must be a string", key)
		}
		return &text, nil
	}
	num := func(key string) (*float64, error) {
		raw, present := fields[key]
		if !present || raw == nil {
			return nil, nil
		}
		number, ok := toFloat(raw)
		if !ok {
			return nil, fmt.Errorf("llm-deepseek: catalog model %s must be a number", key)
		}
		return &number, nil
	}
	id, err := str("id")
	if err != nil {
		return model, err
	}
	if id == nil {
		return model, fmt.Errorf("llm-deepseek: catalog model id is required")
	}
	model.ID = *id
	if model.Name, err = str("name"); err != nil {
		return model, err
	}
	if model.Description, err = str("description"); err != nil {
		return model, err
	}
	if model.ContextWindow, err = num("contextWindow"); err != nil {
		return model, err
	}
	if model.MaxTokens, err = num("maxTokens"); err != nil {
		return model, err
	}
	if model.ImageTargetBytes, err = num("imageTargetBytes"); err != nil {
		return model, err
	}
	if raw, present := fields["inputModalities"]; present && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return model, fmt.Errorf("llm-deepseek: catalog model inputModalities must be an array")
		}
		model.InputModalities = []llm.ModelModality{}
		for _, item := range list {
			text, ok := item.(string)
			if !ok {
				return model, fmt.Errorf("llm-deepseek: catalog model %q inputModalities must contain only \"text\" and \"image\"", model.ID)
			}
			model.InputModalities = append(model.InputModalities, text)
		}
	}
	if raw, present := fields["imagePixelBudget"]; present && raw != nil {
		if raw == "low" {
			model.ImagePixelBudget = &PixelBudget{Low: true}
		} else if number, ok := toFloat(raw); ok {
			model.ImagePixelBudget = &PixelBudget{Pixels: number}
		} else {
			return model, fmt.Errorf("llm-deepseek: catalog model %q imagePixelBudget must be \"low\" or a positive safe integer", model.ID)
		}
	}
	for key, target := range map[string]*string{"systemPromptUpdate": &model.SystemPromptUpdate, "toolUpdate": &model.ToolUpdate} {
		value, err := str(key)
		if err != nil {
			return model, err
		}
		if value != nil {
			*target = *value
		}
	}
	_, model.legacyImageDetail = fields["imageDetail"]
	_, model.legacyImageMaxBytes = fields["imageMaxBytes"]
	return model, nil
}

// Connection is implemented by every connection snapshot the adapter is
// generic over (DSH `C extends DeepSeekConnectionOptions`); a provider's own
// connection type embeds DeepSeekConnectionOptions.
type Connection interface {
	DeepSeek() *DeepSeekConnectionOptions
}

// DeepSeekConnectionOptions are the validated connection facts for one
// operation. ResolveAdapterOptions is the one explicit resolve step producing
// this shape; the adapter trusts it and re-reads it per operation.
type DeepSeekConnectionOptions struct {
	// BaseURL is the Messages API root; custom paths remain unchanged.
	BaseURL string
	// Defaults are the request defaults applied to every call.
	Defaults RequestDefaults
	// MaxTokens is the default per-request output cap.
	MaxTokens float64
	// DefaultContextWindow is used when the selected model has no exact value.
	DefaultContextWindow float64
	// Models are the advisory models exposed to discovery consumers.
	Models []DeepSeekCatalogModel
	// StreamIdleTimeoutMs is the maximum provider idle time while one stream read is outstanding.
	StreamIdleTimeoutMs float64
	// MaxRequestFilesBytes bounds accumulated file-referenced image bytes in one request.
	MaxRequestFilesBytes float64
	// MaxInlineRequestImageBytes bounds accumulated base64 image payload after Files API fallback.
	MaxInlineRequestImageBytes float64
	// MaxImagesPerRequest bounds represented images in one request.
	MaxImagesPerRequest float64
	// ImageOffloadByteQuantum is the raw-byte removal step.
	ImageOffloadByteQuantum float64
	// InlineImageOffloadByteQuantum is the base64-byte removal step.
	InlineImageOffloadByteQuantum float64
	// ImageOffloadCountQuantum is the image-count removal step.
	ImageOffloadCountQuantum float64
	// FilesAPITimeoutMs is the maximum duration of one request-image Files API resolution.
	FilesAPITimeoutMs float64
	// FilePolicy is the upload expiry, refresh, and quota-recovery policy.
	FilePolicy DeepSeekFilePolicy
	// RetryPolicy is the provider-owned model-request retry policy, already resolved.
	RetryPolicy llm.ResolvedRetryPolicy
}

// DeepSeek implements Connection.
func (c *DeepSeekConnectionOptions) DeepSeek() *DeepSeekConnectionOptions { return c }

// model returns the catalog entry for id, or nil.
func (c *DeepSeekConnectionOptions) model(id string) *DeepSeekCatalogModel {
	for i := range c.Models {
		if c.Models[i].ID == id {
			return &c.Models[i]
		}
	}
	return nil
}

// RequestDefaults are the adapter-level request defaults (from plugin config);
// "" = absent.
type RequestDefaults struct {
	Thinking        string
	ReasoningEffort string
}

// DeepSeekRequestAuth is the authentication the provider plugin releases for
// one request and its file operations.
type DeepSeekRequestAuth struct {
	// Headers carry the credential.
	Headers map[string]string
	// Revoked is done when the owner withdraws the credential; nil for
	// credentials that are never withdrawn.
	Revoked context.Context
	// OnRequestError classifies a failure using the captured credential. It
	// returns the error to report, or a non-nil second result when the
	// callback itself failed (the original error is then reported).
	OnRequestError func(err error) (mapped error, failed error)
}

// ReplayDegrade reports unusable native Messages replay metadata.
type ReplayDegrade struct {
	Provider, Model, Reason string
}

// ExtensionsOmitted reports extension fields omitted from one request.
type ExtensionsOmitted struct {
	Provider, Model string
	Fields          []string
	Error           error
}

// ExtensionsUnaccepted reports an extension acceptance failure after HTTP 2xx.
type ExtensionsUnaccepted struct {
	Provider, Model string
	Error           error
}

// DeepSeekAdapterOptions are the constructor options for DeepSeekAdapter: the
// operation-local resolution hooks the plugin owns.
type DeepSeekAdapterOptions[C Connection] struct {
	OnReplayDegrade        func(detail ReplayDegrade)
	OnExtensionsOmitted    func(detail ExtensionsOmitted)
	OnExtensionsUnaccepted func(detail ExtensionsUnaccepted)
	// ProviderName is the provider label for selectors ("" = DeepSeek).
	ProviderName string
	// DiscoverModels is the provider-owned catalog availability (nil = none).
	DiscoverModels func(provider string) ([]llm.LlmModelInfo, error)
	// Options returns the current validated connection facts; called once per operation.
	Options func() (C, error)
	// Connect resolves the connection for one exact-model lookup or prepared
	// call (nil = Options).
	Connect func(signal context.Context) (C, error)
	// Admit refuses a model before any network I/O (nil admits every model).
	Admit func(connection C, model string) error
	// ResolveAuth releases authentication for endpoint from this request's
	// connection snapshot, or nil when the route has no credential for it.
	ResolveAuth func(signal context.Context, connection C, endpoint string) (*DeepSeekRequestAuth, error)
	// MissingCredential is the failure when ResolveAuth releases nothing for
	// the route's own endpoint (nil reports MISSING_CREDENTIAL).
	MissingCredential func(connection C, provider string) error
	// ResolveUserID resolves the harness-home anonymous id.
	ResolveUserID func() string
	// ResolveAttachments resolves the current durable attachment service (nil result rejects image input).
	ResolveAttachments func() attachment.AttachmentStore
	// ResolveImageAccess bridges one attachment reference into the current model-tool execution world.
	ResolveImageAccess func(attachments attachment.AttachmentStore, ref llm.ImageAttachmentRef) *llm.ImageAttachmentAccess
	// ResolveFiles resolves the process-wide upload reuse store.
	ResolveFiles func() *DeepSeekFileStore
	// PrepareExtensions prepares the official API's plugin-contributed top-level fields.
	PrepareExtensions func(request ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error)
	// ResolveHeaders resolves the plugin-registered `x-deepseek-harness-` headers (nil sends none).
	ResolveHeaders func(request ext.DeepSeekLlmApiHeaderRequest) map[string]string
	// HTTPClient is the transport (Go-only; nil = http.DefaultClient
	// semantics with redirects refused).
	HTTPClient HTTPDoer
}

func ptr[T any](value T) *T { return &value }
