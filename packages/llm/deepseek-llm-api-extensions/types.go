// Port of DSH packages/llm/deepseek-llm-api-extensions/src/types.ts.

package deepseekllmapiextensions

import "context"

// DeepSeekLlmApiJson is a lossless JSON value accepted by the DeepSeek
// request body: nil, bool, a number, string, []any, or map[string]any
// (other Go values are detached through encoding/json).
type DeepSeekLlmApiJson = any

// DeepSeekLlmApiHeaderRequest is the request identity visible to header and
// field providers ("" = absent).
type DeepSeekLlmApiHeaderRequest struct {
	// SessionID is the session identity carried by the model request.
	SessionID string
	// Purpose is the auxiliary request classification.
	Purpose string
}

// DeepSeekLlmApiExtensionRequest is the exact serialized request facts
// visible to extension providers.
type DeepSeekLlmApiExtensionRequest struct {
	DeepSeekLlmApiHeaderRequest
	// Body is the base DeepSeek request body before extension fields are
	// merged. Providers must not mutate it.
	Body map[string]DeepSeekLlmApiJson
	// Signal cancels request preparation; providers must stop promptly.
	Signal context.Context
}

// PreparedDeepSeekLlmApiExtension is one prepared field value and its
// optional post-2xx commit.
type PreparedDeepSeekLlmApiExtension struct {
	// Value is merged (detached) under the provider's registered field.
	Value DeepSeekLlmApiJson
	// Accept commits state that depends on confirmed provider acceptance.
	Accept func() error
}

// DeepSeekLlmApiExtensionProvider is the sole provider of one top-level
// request field.
type DeepSeekLlmApiExtensionProvider interface {
	// Prepare prepares one field for an exact serialized request; nil means
	// this request has no value for it.
	Prepare(request DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error)
}

// ExtensionProviderFunc adapts a function to DeepSeekLlmApiExtensionProvider.
type ExtensionProviderFunc func(request DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error)

// Prepare implements DeepSeekLlmApiExtensionProvider.
func (f ExtensionProviderFunc) Prepare(request DeepSeekLlmApiExtensionRequest) (*PreparedDeepSeekLlmApiExtension, error) {
	return f(request)
}

// DeepSeekLlmApiHeaderProvider is the sole provider of one request header.
type DeepSeekLlmApiHeaderProvider interface {
	// Value computes this header synchronously for one model request; ok =
	// false means this request has no value for it.
	Value(request DeepSeekLlmApiHeaderRequest) (value string, ok bool, err error)
}

// HeaderProviderFunc adapts a function to DeepSeekLlmApiHeaderProvider.
type HeaderProviderFunc func(request DeepSeekLlmApiHeaderRequest) (string, bool, error)

// Value implements DeepSeekLlmApiHeaderProvider.
func (f HeaderProviderFunc) Value(request DeepSeekLlmApiHeaderRequest) (string, bool, error) {
	return f(request)
}

// PreparedDeepSeekLlmApiExtensions is every field prepared for one request
// plus their joint acceptance transaction.
type PreparedDeepSeekLlmApiExtensions struct {
	// Fields are detached top-level fields to merge into the base request.
	Fields map[string]DeepSeekLlmApiJson
	// FieldNames lists Fields in registration order.
	FieldNames []string
	accept     func() error
}

// Accept commits every captured provider after HTTP 2xx. Repeated calls join
// the same settlement.
func (p *PreparedDeepSeekLlmApiExtensions) Accept() error {
	if p.accept == nil {
		return nil
	}
	return p.accept()
}
