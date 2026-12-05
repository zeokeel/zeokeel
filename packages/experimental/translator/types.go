// Port of DSH packages/experimental/translator/src/types.ts.
//
// Provider-independent inputs to the experimental translation service.

package translator

import "github.com/zeokeel/zeokeel/packages/core/session"

// TranslationProvider is an explicit anonymous endpoint (`google`, `bing`) or
// native paid model route (`deepseek-account`, `deepseek-official`).
type TranslationProvider = string

// The provider routes.
const (
	ProviderGoogle           TranslationProvider = "google"
	ProviderBing             TranslationProvider = "bing"
	ProviderDeepSeekAccount  TranslationProvider = "deepseek-account"
	ProviderDeepSeekOfficial TranslationProvider = "deepseek-official"
)

// TranslationProviders lists every provider in the DSH union's order.
var TranslationProviders = []TranslationProvider{ProviderGoogle, ProviderBing, ProviderDeepSeekAccount, ProviderDeepSeekOfficial}

// IsTranslationProvider reports whether value is one of the closed union's members.
func IsTranslationProvider(value string) bool {
	for _, provider := range TranslationProviders {
		if provider == value {
			return true
		}
	}
	return false
}

// isAnonymous reports whether provider is an anonymous browser endpoint.
func isAnonymous(provider TranslationProvider) bool {
	return provider == ProviderGoogle || provider == ProviderBing
}

// isPaid reports whether provider is a native paid route.
func isPaid(provider TranslationProvider) bool {
	return provider == ProviderDeepSeekAccount || provider == ProviderDeepSeekOfficial
}

// TranslationRequest is the text and provider-supported language tags
// supplied by a consumer.
type TranslationRequest struct {
	// Text is the complete text submitted to the selected provider.
	Text string `json:"text"`
	// TargetLanguage is the destination language; common Chinese locale tags
	// are normalized per provider.
	TargetLanguage string `json:"targetLanguage"`
	// SourceLanguage is the source language; "" (omission) uses automatic detection.
	SourceLanguage string `json:"sourceLanguage,omitempty"`
	// Provider is the endpoint selection; "" (omission) uses the service's
	// configured provider.
	Provider TranslationProvider `json:"provider,omitempty"`
	// SessionID is an existing Session for durable results; a cache miss
	// requires it to be active. "" (omission) keeps the call stateless.
	SessionID session.SessionID `json:"sessionId,omitempty"`
}

// TranslationSpec is the fully resolved routing and language choices for one
// provider request. A paid provider always carries SessionID.
type TranslationSpec struct {
	// Text is the complete text submitted to the selected provider.
	Text string `json:"text"`
	// TargetLanguage is the destination language tag.
	TargetLanguage string `json:"targetLanguage"`
	// SourceLanguage is the source language tag, or `auto` for automatic detection.
	SourceLanguage string `json:"sourceLanguage"`
	// Provider is the resolved route.
	Provider TranslationProvider `json:"provider"`
	// SessionID is the existing Session for durable translation records ("" = none).
	SessionID session.SessionID `json:"sessionId,omitempty"`
}

// TranslationIdentity is the provider-independent identity of one reusable
// translation.
type TranslationIdentity struct {
	// Provider is the explicit provider route; results from different
	// providers remain distinct.
	Provider string `json:"provider"`
	// Text is the exact submitted source fragment.
	Text string `json:"text"`
	// SourceLanguage is the requested source language, including automatic detection.
	SourceLanguage string `json:"sourceLanguage"`
	// TargetLanguage is the requested destination language.
	TargetLanguage string `json:"targetLanguage"`
	// Recipe is the protocol, endpoint, or model/prompt settings that affect
	// translation semantics.
	Recipe string `json:"recipe"`
}

// TranslationRequestRecord is one translation attempt, committed durably
// before external dispatch (`plugin:translator/request` data).
type TranslationRequestRecord struct {
	TranslationIdentity
	// Metadata is optional provider-owned request details; contains no
	// credential values (nil = absent).
	Metadata any `json:"metadata,omitempty"`
}

// TranslationResultRecord is successful translated text linked to its durable
// request attempt (`plugin:translator/result` data).
type TranslationResultRecord struct {
	// RequestSeq is the sequence of the preceding translator request in the same Session.
	RequestSeq session.SessionSeq `json:"requestSeq"`
	// Text is the complete validated translation.
	Text string `json:"text"`
}

// The plugin record types this package writes.
const (
	RecordRequest session.PluginRecordType = "plugin:translator/request"
	RecordResult  session.PluginRecordType = "plugin:translator/result"
)

// TranslationErrorCode is a failure distinct from caller cancellation and
// service disposal.
type TranslationErrorCode = string

// The failure codes.
const (
	CodeTextLimit       TranslationErrorCode = "TRANSLATION_TEXT_LIMIT"
	CodeHTTPError       TranslationErrorCode = "TRANSLATION_HTTP_ERROR"
	CodeInvalidResponse TranslationErrorCode = "TRANSLATION_INVALID_RESPONSE"
	CodeResponseLimit   TranslationErrorCode = "TRANSLATION_RESPONSE_LIMIT"
	CodeRequestFailed   TranslationErrorCode = "TRANSLATION_REQUEST_FAILED"
	CodeTimeout         TranslationErrorCode = "TRANSLATION_TIMEOUT"
	CodeSessionRequired TranslationErrorCode = "TRANSLATION_SESSION_REQUIRED"
	CodeSessionInactive TranslationErrorCode = "TRANSLATION_SESSION_INACTIVE"
	CodeStorageError    TranslationErrorCode = "TRANSLATION_STORAGE_ERROR"
	CodeUnavailable     TranslationErrorCode = "TRANSLATION_UNAVAILABLE"
)
