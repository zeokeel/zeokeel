// Port of DSH packages/experimental/translator/src/provider.ts.
//
// Anonymous provider protocols, bounded JSON intake and normalized Chinese
// language tags.

package translator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// AnonymousRecipe identifies anonymous request semantics without
// provider-specific language normalization: the protocol revision and the
// effective endpoint fingerprint (raw endpoint values are excluded from
// stored recipes; provider-owned query parameters do not count).
func AnonymousRecipe(provider TranslationProvider, config Config) string {
	endpoint := config.BingEndpoint
	owned := []string{"from", "to", "isEnterpriseClient"}
	revision := "bing-edge-v1"
	if provider == ProviderGoogle {
		endpoint = config.GoogleEndpoint
		owned = []string{"client", "sl", "tl", "dt", "q"}
		revision = "google-form-v1"
	}
	parsed, err := parseEndpoint(endpoint)
	if err != nil {
		// Config validation admits only parseable endpoints.
		parsed = &endpointURL{base: endpoint}
	}
	for _, key := range owned {
		parsed.delete(key)
	}
	digest := sha256.Sum256([]byte(parsed.href()))
	recipe, _ := json.Marshal([]string{revision, hex.EncodeToString(digest[:])})
	return string(recipe)
}

// language normalizes the common Chinese locale tags per provider.
func language(tag string, provider TranslationProvider) string {
	switch strings.ToLower(tag) {
	case "zh", "zh-cn", "zh-sg", "zh-hans":
		if provider == ProviderGoogle {
			return "zh-CN"
		}
		return "zh-Hans"
	case "zh-tw", "zh-hk", "zh-mo", "zh-hant":
		if provider == ProviderGoogle {
			return "zh-TW"
		}
		return "zh-Hant"
	}
	return tag
}

// preparedRequest is one external request (DSH `{ url, init }`).
type preparedRequest struct {
	url         string
	body        string
	contentType string
}

func requestFor(spec TranslationSpec, config Config) (preparedRequest, error) {
	source := language(spec.SourceLanguage, spec.Provider)
	target := language(spec.TargetLanguage, spec.Provider)
	switch spec.Provider {
	case ProviderGoogle:
		url, err := parseEndpoint(config.GoogleEndpoint)
		if err != nil {
			return preparedRequest{}, err
		}
		form := []queryPair{{"client", "gtx"}, {"sl", source}, {"tl", target}, {"dt", "t"}, {"q", spec.Text}}
		for _, pair := range form {
			url.delete(pair.name)
		}
		return preparedRequest{url: url.href(), body: serializeQuery(form), contentType: "application/x-www-form-urlencoded"}, nil
	default:
		url, err := parseEndpoint(config.BingEndpoint)
		if err != nil {
			return preparedRequest{}, err
		}
		if source != "auto" {
			url.set("from", source)
		} else {
			url.delete("from")
		}
		url.set("to", target)
		url.set("isEnterpriseClient", "false")
		body, err := json.Marshal([]string{spec.Text})
		if err != nil {
			return preparedRequest{}, err
		}
		return preparedRequest{url: url.href(), body: string(body), contentType: "application/json"}, nil
	}
}

func invalidResponse(provider TranslationProvider) *TranslationError {
	return NewTranslationError(CodeInvalidResponse, provider+" returned an invalid translation response")
}

func translationOf(payload any, provider TranslationProvider) (string, error) {
	array, ok := payload.([]any)
	if !ok {
		return "", invalidResponse(provider)
	}
	var first any
	if len(array) > 0 {
		first = array[0]
	}
	if provider == ProviderGoogle {
		segments, ok := first.([]any)
		if !ok || len(segments) == 0 {
			return "", invalidResponse(provider)
		}
		var out strings.Builder
		for _, segment := range segments {
			parts, ok := segment.([]any)
			if !ok {
				return "", invalidResponse(provider)
			}
			var text any
			if len(parts) > 0 {
				text = parts[0]
			}
			value, ok := text.(string)
			if !ok {
				return "", invalidResponse(provider)
			}
			out.WriteString(value)
		}
		return out.String(), nil
	}
	object, ok := first.(map[string]any)
	if !ok {
		return "", invalidResponse(provider)
	}
	translations, ok := object["translations"].([]any)
	if !ok {
		return "", invalidResponse(provider)
	}
	var translated any
	if len(translations) > 0 {
		translated = translations[0]
	}
	entry, ok := translated.(map[string]any)
	if !ok {
		return "", invalidResponse(provider)
	}
	text, ok := entry["text"].(string)
	if !ok {
		return "", invalidResponse(provider)
	}
	return text, nil
}

func responseJSON(response *http.Response, config Config, provider TranslationProvider) (any, error) {
	// A null-body status (204/205/304) has no readable stream (DSH `response.body === null`).
	if response.Body == nil || response.Body == http.NoBody {
		return nil, invalidResponse(provider)
	}
	var chunks bytes.Buffer
	buffer := make([]byte, 32*1024)
	for {
		n, err := response.Body.Read(buffer)
		if n > 0 {
			if chunks.Len()+n > config.MaxResponseBytes {
				return nil, NewTranslationError(CodeResponseLimit,
					fmt.Sprintf("%s translation response exceeds %d bytes", provider, config.MaxResponseBytes))
			}
			chunks.Write(buffer[:n])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	var payload any
	if err := json.Unmarshal(chunks.Bytes(), &payload); err != nil {
		return nil, NewTranslationError(CodeInvalidResponse, provider+" returned invalid translation JSON")
	}
	return payload, nil
}

// errRedirect refuses a redirect (DSH `redirect: 'error'`).
var errRedirect = errors.New("translation redirects are refused")

// httpClient sends without cookies, credentials or redirects; it uses the
// process default transport (DSH's global fetch dispatcher).
var httpClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirect }}

// TranslateText sends one bounded request without cookies, credentials,
// redirects or provider fallback, and returns the provider-translated text, or
// a safe failure preserving cancellation (the cause of signal).
func TranslateText(spec TranslationSpec, config Config, signal context.Context) (string, error) {
	deadline, err := newDeadline(signal, config.TimeoutMs)
	if err != nil {
		return "", err
	}
	defer deadline.Dispose()
	text, err := translateText(spec, config, deadline.Signal)
	if err == nil {
		return text, nil
	}
	if expired := timeout.TimeoutOf(deadline.Signal, CodeTimeout); expired != nil && !sameReason(expired, signal) {
		return "", NewTranslationError(CodeTimeout,
			fmt.Sprintf("%s translation timed out after %sms", spec.Provider, strconv.FormatFloat(expired.TimeoutMs, 'f', -1, 64)))
	}
	if cause := aborted(deadline.Signal); cause != nil {
		return "", cause
	}
	if translation, ok := AsTranslationError(err); ok {
		return "", translation
	}
	return "", NewTranslationError(CodeRequestFailed, spec.Provider+" translation request failed")
}

func translateText(spec TranslationSpec, config Config, signal context.Context) (string, error) {
	if cause := aborted(signal); cause != nil {
		return "", cause
	}
	if spec.Text == "" {
		return "", nil
	}
	prepared, err := requestFor(spec, config)
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(signal, http.MethodPost, prepared.url, strings.NewReader(prepared.body))
	if err != nil {
		return "", err
	}
	request.Header.Set("content-type", prepared.contentType)
	response, err := httpClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return "", NewTranslationError(CodeHTTPError, fmt.Sprintf("%s translation failed (HTTP %d)", spec.Provider, response.StatusCode))
	}
	payload, err := responseJSON(response, config, spec.Provider)
	if err != nil {
		return "", err
	}
	if cause := aborted(signal); cause != nil {
		return "", cause
	}
	return translationOf(payload, spec.Provider)
}
