// Port of DSH packages/llm/llm-pi-ai/src/discovery.ts.

package llmpiai

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var listableProtocols = map[string]bool{"anthropic-messages": true, "google-generative-ai": true, "openai-completions": true, "openai-responses": true}

const (
	anthropicModelLimit = 1000
	geminiModelLimit    = 1000
	maxResponseBytes    = 4 * 1024 * 1024
)

func capacity(candidates ...any) *int64 {
	for _, candidate := range candidates {
		if n, ok := candidate.(float64); ok && n > 0 && n == math.Trunc(n) && !math.IsInf(n, 0) {
			v := int64(n)
			return &v
		}
	}
	return nil
}

func label(candidates ...any) string {
	for _, candidate := range candidates {
		if s, ok := candidate.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

var trailingSlashes = regexp.MustCompile(`/+$`)

func listingURL(baseURL, api string) string {
	base := trailingSlashes.ReplaceAllString(baseURL, "")
	if api == "google-generative-ai" {
		return base + "/models?pageSize=" + strconv.Itoa(geminiModelLimit)
	}
	if api != "anthropic-messages" {
		return base + "/models"
	}
	root := strings.TrimSuffix(base, "/v1")
	return root + "/v1/models?limit=" + strconv.Itoa(anthropicModelLimit)
}

func discoveryFailed(message string, cause error) error {
	return llm.NewLlmError(message, "DISCOVERY_FAILED", &llm.LlmErrorOptions{Cause: cause})
}

func readBounded(response *http.Response, url string) (string, error) {
	oversized := discoveryFailed(fmt.Sprintf("%s answered with more than %d bytes", url, maxResponseBytes), nil)
	if response.ContentLength > maxResponseBytes {
		return "", oversized
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return "", err
	}
	if len(body) > maxResponseBytes {
		return "", oversized
	}
	return string(body), nil
}

func readListing(body any) ([]llm.LlmDiscoveredModel, error) {
	type listed struct {
		key string
		raw any
	}
	var rows []listed
	if data, ok := arrField(body, "data"); ok {
		for _, raw := range data {
			rows = append(rows, listed{raw: raw})
		}
	} else {
		models := objField(body, "models")
		if models == nil {
			return nil, discoveryFailed(`the endpoint's model listing has neither a "data" array nor a "models" object; `+
				"enter this provider's models by hand", nil)
		}
		for _, key := range models.ordered() {
			raw, _ := models.get(key)
			if _, ok := raw.(*jsObject); ok {
				rows = append(rows, listed{key: key, raw: raw})
			}
		}
	}
	models := []llm.LlmDiscoveredModel{}
	for _, row := range rows {
		entry := row.raw
		get := func(key string) any { v, _ := anyField(entry, key); return v }
		id := label(row.key, get("id"))
		if id == "" {
			continue
		}
		name := label(get("name"), get("display_name"), get("displayName"))
		if name == "" {
			name = id
		}
		limit := objField(entry, "limit")
		limitField := func(key string) any { v, _ := anyField(limit, key); return v }
		topProvider := objField(entry, "top_provider")
		topMax, _ := anyField(topProvider, "max_completion_tokens")
		models = append(models, llm.LlmDiscoveredModel{
			ID: id, Name: name,
			ContextWindow: capacity(get("contextWindow"), get("context_window"), get("context_length"), get("max_input_tokens"), limitField("context")),
			MaxTokens:     capacity(get("maxOutputTokens"), get("max_output_tokens"), get("maxTokens"), get("max_tokens"), limitField("output"), topMax),
		})
	}
	return models, nil
}

func readGeminiListing(body any) ([]llm.LlmDiscoveredModel, error) {
	listed, ok := arrField(body, "models")
	if !ok {
		return nil, discoveryFailed(`the endpoint's model listing has no "models" array; enter this provider's models by hand`, nil)
	}
	models := []llm.LlmDiscoveredModel{}
	for _, entry := range listed {
		if methods, ok := arrField(entry, "supportedGenerationMethods"); ok {
			found := false
			for _, m := range methods {
				if m == "generateContent" {
					found = true
				}
			}
			if !found {
				continue
			}
		}
		name, _ := anyField(entry, "name")
		id := strings.TrimPrefix(label(name), "models/")
		if id == "" {
			continue
		}
		display, _ := anyField(entry, "displayName")
		inputLimit, _ := anyField(entry, "inputTokenLimit")
		outputLimit, _ := anyField(entry, "outputTokenLimit")
		shown := label(display)
		if shown == "" {
			shown = id
		}
		models = append(models, llm.LlmDiscoveredModel{ID: id, Name: shown, ContextWindow: capacity(inputLimit), MaxTokens: capacity(outputLimit)})
	}
	return models, nil
}

func usableProbeKey(raw string) (string, error) {
	checked := credentials.NormalizeApiKey(raw)
	if checked.OK {
		return checked.Value, nil
	}
	message := "this provider's API key contains characters no HTTP header can carry; paste the raw key only"
	if checked.Reason == credentials.ApiKeyEmpty {
		message = "this provider's API key is blank; enter it on the Models page, or clear it to probe unauthenticated"
	}
	return "", llm.NewLlmError(message, llm.InvalidCredentialCode, nil)
}

// storedDiscoveryProfile is StoredModelDiscoveryProfile.
type storedDiscoveryProfile struct {
	headers       map[string]string
	resolveAPIKey func() (*string, error)
}

// discoverModels is discovery.ts discoverModels.
func discoverModels(client *http.Client, signal context.Context, request llm.LlmModelDiscoveryRequest, stored func() *storedDiscoveryProfile) ([]llm.LlmDiscoveredModel, error) {
	if request.Provider != "" {
		if installed := catalogModels(request.Provider); len(installed) > 0 {
			out := make([]llm.LlmDiscoveredModel, len(installed))
			for i, model := range installed {
				contextWindow, maxTokens := int64(model.ContextWindow), int64(model.MaxTokens)
				out[i] = llm.LlmDiscoveredModel{ID: model.ID, Name: model.Name, ContextWindow: &contextWindow, MaxTokens: &maxTokens, InputModalities: append([]string(nil), model.Input...)}
			}
			return out, nil
		}
	}
	if request.BaseURL == "" {
		return nil, discoveryFailed(fmt.Sprintf("pi-ai ships no catalog for provider %q, so its models can only come from its"+
			" endpoint; set a baseURL, or enter this provider's models by hand", request.Provider), nil)
	}
	api := request.API
	if api == "" {
		api = "openai-completions"
	}
	if !listableProtocols[api] {
		return nil, llm.NewLlmError(fmt.Sprintf("pi-ai protocol %q has no model listing this build can read; enter this provider's models by hand", api), "DISCOVERY_UNSUPPORTED", nil)
	}
	url := listingURL(request.BaseURL, api)
	var profile *storedDiscoveryProfile
	if stored != nil {
		profile = stored()
	}
	var supplied *string
	if request.APIKey != "" {
		supplied = &request.APIKey
	} else if profile != nil {
		key, err := profile.resolveAPIKey()
		if err != nil {
			return nil, err
		}
		supplied = key
	}
	var apiKey string
	if supplied != nil {
		key, err := usableProbeKey(*supplied)
		if err != nil {
			return nil, err
		}
		apiKey = key
	}
	if signal == nil {
		signal = context.Background()
	}
	aborted := func(err error) error {
		return llm.NewLlmError("model discovery aborted by caller", "ABORTED", &llm.LlmErrorOptions{Cause: err})
	}
	req, err := http.NewRequestWithContext(signal, http.MethodGet, url, nil)
	if err != nil {
		return nil, discoveryFailed("could not reach "+url, err)
	}
	if profile != nil {
		for _, name := range sortedKeys(profile.headers) {
			req.Header.Set(name, profile.headers[name])
		}
	}
	req.Header.Set("accept", "application/json")
	switch {
	case api == "anthropic-messages":
		req.Header.Set("anthropic-version", anthropicVersion)
		if supplied != nil {
			req.Header.Set("x-api-key", apiKey)
		}
	case api == "google-generative-ai":
		if supplied != nil {
			req.Header.Set("x-goog-api-key", apiKey)
		}
	case supplied != nil:
		req.Header.Set("authorization", "Bearer "+apiKey)
	}
	attribution, err := llm.AttributionHeaders(nil)
	if err != nil {
		return nil, discoveryFailed("could not reach "+url, err)
	}
	for name, value := range attribution {
		req.Header.Set(name, value)
	}
	response, err := client.Do(req)
	if err != nil {
		if signal.Err() != nil {
			return nil, aborted(err)
		}
		return nil, discoveryFailed("could not reach "+url, err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		hint := ""
		if response.StatusCode == 401 || response.StatusCode == 403 {
			hint = "; check the API key"
		}
		return nil, discoveryFailed(fmt.Sprintf("%s answered %d%s", url, response.StatusCode, hint), nil)
	}
	text, err := readBounded(response, url)
	if err != nil {
		if signal.Err() != nil {
			return nil, aborted(err)
		}
		return nil, err
	}
	body, err := jsonParse(text)
	if err != nil {
		return nil, discoveryFailed(url+" did not answer with JSON", err)
	}
	if api == "google-generative-ai" {
		return readGeminiListing(body)
	}
	return readListing(body)
}
