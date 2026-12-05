// Go-only port of pi-ai 1.7.0 api/azure-openai-responses.js and
// api/azure-openai-config.js: the OpenAI Responses body on an Azure OpenAI
// deployment endpoint (api-key header, api-version query, deployment-name
// model). DSH reaches it through @earendil-works/pi-ai; no DSH file.

package llmpiai

import (
	"fmt"
	"iter"
	"net/http"
	"strings"
)

// azureToolCallProviders is AZURE_TOOL_CALL_PROVIDERS.
var azureToolCallProviders = map[string]bool{"openai": true, "openai-codex": true, "opencode": true, "azure": true}

// azureDefaultAPIVersion is DEFAULT_AZURE_API_VERSION.
const azureDefaultAPIVersion = "v1"

// azureConfig is resolveAzureConfig's result.
type azureConfig struct {
	baseURL    string
	apiVersion string
}

// streamAzureOpenAIResponses is azure-openai-responses.js streamSimple.
func streamAzureOpenAIResponses(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
	if options.APIKey == nil || *options.APIKey == "" {
		return setupError(model, fmt.Errorf("No API key for provider: %s", model.Provider), options.Signal)
	}
	maxTokens := buildBaseMaxTokens(model, messages, options)
	reasoningEffort := ""
	if options.Reasoning != "" {
		if level := clampThinkingLevel(model, options.Reasoning); level != "off" {
			reasoningEffort = level
		}
	}
	opts := responsesOptions{piStreamOptions: options, maxTokens: maxTokens, reasoningEffort: reasoningEffort}
	return azureResponsesStream(client, model, messages, opts)
}

// azureResponsesStream is azure-openai-responses.js stream.
func azureResponsesStream(client *http.Client, model *piModel, context []*piMessage, options responsesOptions) iter.Seq[piEvent] {
	return func(yield func(piEvent) bool) {
		compat := responsesCompatOf(model)
		if model.compatBool("supportsStrictMode") == nil {
			compat.supportsStrictMode = true
		}
		normalized := resolveTranscript(context, compat.supportsMidConvoSystemMessages)
		output := emptyAssistant(model, "pending")
		output.API = "azure-openai-responses"
		stopped := false
		push := func(ev piEvent) {
			if !stopped && !yield(ev) {
				stopped = true
			}
		}
		fail := func(err error) {
			output.StopReason = "error"
			if aborted(options.Signal) {
				output.StopReason = "aborted"
			}
			message := formatProviderError(azureProviderError(err), "Azure OpenAI API error")
			output.ErrorMessage = &message
			push(piEvent{Type: "error", Message: output})
		}
		config, err := resolveAzureConfig(model, options)
		if err != nil {
			fail(err)
			return
		}
		deployment := resolveDeploymentName(model, options)
		params, err := azureResponsesParams(model, normalized, options, compat, deployment)
		if err != nil {
			fail(err)
			return
		}
		headers := newHeaderList().
			set("api-key", *options.APIKey).
			set("content-type", "application/json").
			set("accept", "application/json").
			mergeMap(model.Headers).merge(options.Headers)
		endpoint := strings.TrimRight(config.baseURL, "/") + "/responses?api-version=" + config.apiVersion
		response, err := postStream(client, options.Signal, options.TimeoutMs, endpoint, headers, params)
		if err != nil {
			fail(err)
			return
		}
		defer response.Body.Close()
		push(piEvent{Type: "start"})
		streamErr := processResponsesStream(response, output, push, func() bool { return stopped }, options)
		if stopped {
			return
		}
		if streamErr != nil {
			fail(streamErr)
			return
		}
		if aborted(options.Signal) {
			fail(&piError{message: "Request was aborted"})
			return
		}
		if output.StopReason == "pending" {
			fail(&piError{message: "Azure OpenAI Responses stream ended without a stop reason"})
			return
		}
		if output.StopReason == "aborted" || output.StopReason == "error" {
			message := "An unknown error occurred"
			if output.ErrorMessage != nil && *output.ErrorMessage != "" {
				message = *output.ErrorMessage
			}
			fail(&piError{message: message})
			return
		}
		push(piEvent{Type: "done", Message: output})
	}
}

// azureProviderError is normalizeProviderError for an Azure SDK error: the raw
// HTTP body with its status.
func azureProviderError(err error) error {
	var failure *httpFailure
	if !asHTTPFailure(err, &failure) {
		return err
	}
	status := failure.status
	inner := failure.body
	if parsed, parseErr := jsonParse(failure.body); parseErr == nil {
		if errorValue, ok := anyField(parsed, "error"); ok && jsTruthy(errorValue) {
			inner = jsStringify(errorValue)
		}
	}
	return &providerError{status: &status, message: inner, body: inner, hasBody: true, cause: err}
}

// azureResponsesParams is azure-openai-responses.js buildParams.
func azureResponsesParams(model *piModel, context []*piMessage, options responsesOptions, compat responsesCompat, deployment string) (*jsObject, error) {
	input, requestTools, err := renderResponsesTranscriptFor(model, context, compat, nil, azureToolCallProviders)
	if err != nil {
		return nil, err
	}
	params := newJSObject().set("model", deployment).set("input", input).set("stream", true)
	if compat.promptCacheKeyMode != "disabled" && options.SessionID != "" {
		params.set("prompt_cache_key", clampRunes(options.SessionID, 64))
	}
	params.set("store", false)
	if options.maxTokens > 0 {
		params.set("max_output_tokens", float64(max(options.maxTokens, openAIResponsesMinOutputTokens)))
	}
	if options.Temperature != nil {
		params.set("temperature", *options.Temperature)
	}
	if len(requestTools) > 0 {
		params.set("tools", responsesTools(requestTools, compat, false))
	}
	if model.Reasoning {
		if options.reasoningEffort != "" {
			params.set("reasoning", newJSObject().set("effort", mappedLevel(model, options.reasoningEffort)).set("summary", "auto"))
			params.set("include", []any{"reasoning.encrypted_content"})
		} else {
			off, present := model.ThinkingLevelMap["off"]
			if !present || off != nil {
				effort := "none"
				if off != nil {
					effort = *off
				}
				params.set("reasoning", newJSObject().set("effort", effort))
			}
		}
	}
	return params, nil
}

// resolveAzureConfig is api/azure-openai-config.js resolveAzureConfig.
func resolveAzureConfig(model *piModel, options responsesOptions) (azureConfig, error) {
	baseURL, err := resolveAzureBaseURL(model, options)
	if err != nil {
		return azureConfig{}, err
	}
	apiVersion := providerEnv("AZURE_OPENAI_API_VERSION", options.Env)
	// The Azure SDK pins api-version to "v1" for the /openai/v1 base path it
	// builds for Azure hosts; the configured version applies elsewhere.
	if apiVersion == "" {
		apiVersion = azureDefaultAPIVersion
	}
	return azureConfig{baseURL: baseURL, apiVersion: apiVersion}, nil
}

// resolveAzureBaseURL is resolveAzureBaseUrl + normalizeAzureBaseUrl.
func resolveAzureBaseURL(model *piModel, options responsesOptions) (string, error) {
	baseURL := strings.TrimSpace(providerEnv("AZURE_OPENAI_BASE_URL", options.Env))
	resourceName := providerEnv("AZURE_OPENAI_RESOURCE_NAME", options.Env)
	if baseURL == "" && resourceName != "" {
		baseURL = "https://" + resourceName + ".openai.azure.com/openai/v1"
	}
	if baseURL == "" {
		baseURL = model.BaseURL
	}
	if baseURL == "" {
		return "", fmt.Errorf("Azure OpenAI base URL is required. Set AZURE_OPENAI_BASE_URL or AZURE_OPENAI_RESOURCE_NAME, or pass azureBaseUrl, azureResourceName, or model.baseUrl.")
	}
	return normalizeAzureBaseURL(baseURL)
}

// normalizeAzureBaseURL is normalizeAzureBaseUrl.
func normalizeAzureBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := parseURL(trimmed)
	// WHATWG's URL constructor requires a scheme and authority; a bare path is
	// not an Azure endpoint.
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("Invalid Azure OpenAI base URL: %s", raw)
	}
	host := parsed.Hostname()
	isAzureHost := strings.HasSuffix(host, ".openai.azure.com") ||
		strings.HasSuffix(host, ".cognitiveservices.azure.com") ||
		strings.HasSuffix(host, ".ai.azure.com")
	normalizedPath := strings.TrimRight(parsed.Path, "/")
	// Ensure Azure hosts have /openai/v1 as base path so the SDK can append
	// /deployments/<model>/... and ?api-version=v1.
	if isAzureHost && (normalizedPath == "" || normalizedPath == "/" || normalizedPath == "/openai" || normalizedPath == "/openai/v1/responses") {
		parsed.Path = "/openai/v1"
		parsed.RawQuery = ""
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

// resolveDeploymentName is resolveDeploymentName (model.id mapped through
// AZURE_OPENAI_DEPLOYMENT_NAME_MAP).
func resolveDeploymentName(model *piModel, options responsesOptions) string {
	mapped := providerEnv("AZURE_OPENAI_DEPLOYMENT_NAME_MAP", options.Env)
	if mapped != "" {
		for _, entry := range strings.Split(mapped, ",") {
			trimmed := strings.TrimSpace(entry)
			if trimmed == "" {
				continue
			}
			modelID, deployment, ok := strings.Cut(trimmed, "=")
			if !ok || modelID == "" || deployment == "" {
				continue
			}
			if strings.TrimSpace(modelID) == model.ID {
				return strings.TrimSpace(deployment)
			}
		}
	}
	return model.ID
}
