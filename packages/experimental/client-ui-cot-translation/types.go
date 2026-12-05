// Port of DSH packages/experimental/client-ui-cot-translation/src/types.ts:
// browser-safe translation preferences and Remote metadata.

package cottranslation

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/experimental/translator"
)

// CotTranslationPreferences is the translation choice; targetLanguage "auto"
// targets the active browser UI language.
type CotTranslationPreferences struct {
	// Provider is the explicit provider; requests never fall back to another.
	Provider translator.TranslationProvider `json:"provider"`
	// TargetLanguage is a BCP 47 language code, or auto to follow the UI language.
	TargetLanguage string `json:"targetLanguage"`
}

// CotTranslationSnapshot is the authoritative Host metadata read before any
// reasoning is submitted.
type CotTranslationSnapshot struct {
	// MaxTextChars is the maximum UTF-16 length accepted by one request.
	MaxTextChars int `json:"maxTextChars"`
	// Preferences are the current accepted provider and target language.
	Preferences CotTranslationPreferences `json:"preferences"`
	// AvailableProviders are the anonymous endpoints and eligible native paid routes.
	AvailableProviders []translator.TranslationProvider `json:"availableProviders"`
}

// ErrorFailed is the Remote error code of a provider or input failure,
// without original text or response details.
const ErrorFailed = "cotTranslation/failed"

// RemoteRequest is the `cotTranslation/translate` `request` parameter: the
// strict wire codec of `TranslationRequest` (required text and
// targetLanguage, optional sourceLanguage, provider enum and sessionId, no
// other keys).
type RemoteRequest struct {
	translator.TranslationRequest
}

var requestFields = map[string]bool{"text": true, "targetLanguage": true, "sourceLanguage": true, "provider": true, "sessionId": true}

// UnmarshalJSON implements the strict codec.
func (r *RemoteRequest) UnmarshalJSON(data []byte) error {
	var members map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&members); err != nil || members == nil {
		return fmt.Errorf("request must be an object")
	}
	for key := range members {
		if !requestFields[key] {
			return fmt.Errorf("request has unrecognized key %q", key)
		}
	}
	text := func(key string, required bool) (string, bool, error) {
		raw, ok := members[key]
		if !ok {
			if required {
				return "", false, fmt.Errorf("request.%s is required", key)
			}
			return "", false, nil
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return "", false, fmt.Errorf("request.%s must be a string", key)
		}
		return value, true, nil
	}
	var request translator.TranslationRequest
	var err error
	if request.Text, _, err = text("text", true); err != nil {
		return err
	}
	if request.TargetLanguage, _, err = text("targetLanguage", true); err != nil {
		return err
	}
	if request.SourceLanguage, _, err = text("sourceLanguage", false); err != nil {
		return err
	}
	provider, present, err := text("provider", false)
	if err != nil {
		return err
	}
	if present && !translator.IsTranslationProvider(provider) {
		return fmt.Errorf("request.provider must be one of google, bing, deepseek-account, deepseek-official")
	}
	request.Provider = provider
	id, _, err := text("sessionId", false)
	if err != nil {
		return err
	}
	request.SessionID = session.SessionID(id)
	r.TranslationRequest = request
	return nil
}
