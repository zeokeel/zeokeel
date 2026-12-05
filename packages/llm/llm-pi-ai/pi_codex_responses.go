// Go-only port of pi-ai 1.7.0 api/openai-codex-responses.js (SSE transport):
// the ChatGPT Codex backend's Responses dialect, authenticated with a ChatGPT
// OAuth access token (JWT carrying chatgpt_account_id), with the zstd request
// compression pi-ai's Node build applies to the SSE endpoint. DSH reaches it
// through @earendil-works/pi-ai; no DSH file.

package llmpiai

import (
	"encoding/base64"
	"fmt"
	"iter"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	// codexDefaultBaseURL is DEFAULT_CODEX_BASE_URL.
	codexDefaultBaseURL = "https://chatgpt.com/backend-api"
	// codexJWTPath is JWT_CLAIM_PATH.
	codexJWTPath = "https://api.openai.com/auth"
	// codexRequestCompressionZstdLevel is REQUEST_COMPRESSION_ZSTD_LEVEL.
	codexRequestCompressionZstdLevel = 3
)

// compressCodexRequestBody is pi-ai's compressRequestBodyZstd: a zstd frame at
// level 3 for the SSE request body. pi-ai can only compress where node:zlib
// exposes zstdCompressSync and otherwise sends the plain JSON (its documented
// non-Node fallback); this build always compresses, which the backend accepts
// in every runtime.
func compressCodexRequestBody(payload []byte) ([]byte, bool) {
	encoder, err := zstd.NewWriter(nil,
		zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(codexRequestCompressionZstdLevel)),
		zstd.WithEncoderCRC(false),
	)
	if err != nil {
		return nil, false
	}
	defer encoder.Close()
	return encoder.EncodeAll(payload, nil), true
}

// streamOpenAICodexResponses is openai-codex-responses.js streamSimple.
func streamOpenAICodexResponses(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
	if options.APIKey == nil || *options.APIKey == "" {
		return setupError(model, fmt.Errorf("No API key for provider: %s", model.Provider), options.Signal)
	}
	maxTokens := buildBaseMaxTokens(model, messages, options)
	reasoningEffort := "none"
	if options.Reasoning != "" {
		if level := clampThinkingLevel(model, options.Reasoning); level != "off" {
			reasoningEffort = level
		} else if !model.Reasoning {
			reasoningEffort = ""
		}
	} else if !model.Reasoning {
		reasoningEffort = ""
	}
	opts := responsesOptions{piStreamOptions: options, maxTokens: maxTokens, reasoningEffort: reasoningEffort, codexEvents: true}
	return codexResponsesStream(client, model, messages, opts)
}

// codexResponsesStream is openai-codex-responses.js stream (SSE path).
func codexResponsesStream(client *http.Client, model *piModel, context []*piMessage, options responsesOptions) iter.Seq[piEvent] {
	return func(yield func(piEvent) bool) {
		compat := responsesCompatOf(model)
		if model.compatBool("supportsStrictMode") == nil {
			compat.supportsStrictMode = true
		}
		// Codex sends `"strict": null` for every tool (toolOptions.strict = null).
		compat.explicitStrictNull = true
		normalized := resolveTranscript(context, compat.supportsMidConvoSystemMessages)
		output := emptyAssistant(model, "pending")
		output.API = "openai-codex-responses"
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
			message := formatProviderError(err, "")
			output.ErrorMessage = &message
			push(piEvent{Type: "error", Message: output})
		}
		accountID, err := extractCodexAccountID(*options.APIKey)
		if err != nil {
			fail(err)
			return
		}
		cacheSessionID := options.SessionID
		if options.CacheRetention == "none" {
			cacheSessionID = ""
		}
		if len(cacheSessionID) > 64 {
			cacheSessionID = jsSlice(cacheSessionID, 64)
		}
		body, err := codexRequestBody(model, normalized, options, cacheSessionID, compat)
		if err != nil {
			fail(err)
			return
		}
		// pi-ai prefers the WebSocket transport unless the caller asked for SSE
		// or an earlier transport failure retired this session's socket.
		if options.Transport != "sse" && !codexWSFallbackActive(cacheSessionID) {
			if handled := codexWebSocketTurn(codexWebSocketDial, model, body, options, output, push,
				func() bool { return stopped }, accountID, *options.APIKey, cacheSessionID); handled {
				return
			}
		}
		headers := newHeaderList().
			set("originator", "pi").
			mergeMap(model.Headers).
			merge(options.Headers).
			set("Authorization", "Bearer "+*options.APIKey).
			set("chatgpt-account-id", accountID).
			set("OpenAI-Beta", "responses=experimental").
			set("accept", "text/event-stream").
			set("content-type", "application/json")
		if cacheSessionID != "" {
			headers.set("session-id", cacheSessionID)
			headers.set("x-client-request-id", cacheSessionID)
		}
		// The SSE request body is zstd-compressed and declared as such; the
		// WebSocket transport above sends the uncompressed JSON frame.
		payload := []byte(jsStringify(body))
		var encoded any = encodedBody(payload)
		if compressed, ok := compressCodexRequestBody(payload); ok {
			headers.set("content-encoding", "zstd")
			encoded = encodedBody(compressed)
		}
		response, err := postStream(client, options.Signal, options.TimeoutMs, resolveCodexURL(model.BaseURL), headers, encoded)
		if err != nil {
			var failure *httpFailure
			if asHTTPFailure(err, &failure) {
				fail(&piError{message: codexErrorMessage(failure)})
				return
			}
			if !aborted(options.Signal) && isTimeoutError(err) && options.TimeoutMs != nil {
				fail(&piError{message: fmt.Sprintf("Codex SSE response headers timed out after %.0fms", *options.TimeoutMs)})
				return
			}
			fail(err)
			return
		}
		defer response.Body.Close()
		push(piEvent{Type: "start"})
		err = processResponsesStream(response, output, push, func() bool { return stopped }, options)
		if stopped {
			return
		}
		if err != nil {
			fail(err)
			return
		}
		if aborted(options.Signal) {
			fail(&piError{message: "Request was aborted"})
			return
		}
		if output.StopReason == "pending" {
			fail(&piError{message: "Codex stream ended without a stop reason"})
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

// resolveCodexURL is resolveCodexUrl.
func resolveCodexURL(baseURL string) string {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		raw = codexDefaultBaseURL
	}
	normalized := strings.TrimRight(raw, "/")
	if strings.HasSuffix(normalized, "/codex/responses") {
		return normalized
	}
	if strings.HasSuffix(normalized, "/codex") {
		return normalized + "/responses"
	}
	return normalized + "/codex/responses"
}

// extractCodexAccountID is extractAccountId: the chatgpt_account_id claim of
// the access token's payload.
func extractCodexAccountID(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("Failed to extract accountId from token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", fmt.Errorf("Failed to extract accountId from token")
	}
	parsed, err := jsonParse(string(payload))
	if err != nil {
		return "", fmt.Errorf("Failed to extract accountId from token")
	}
	auth := objField(parsed, codexJWTPath)
	if auth == nil {
		return "", fmt.Errorf("Failed to extract accountId from token")
	}
	accountID, _ := strField(auth, "chatgpt_account_id")
	if accountID == "" {
		return "", fmt.Errorf("Failed to extract accountId from token")
	}
	return accountID, nil
}

// codexRequestBody is buildRequestBody.
func codexRequestBody(model *piModel, context []*piMessage, options responsesOptions, cacheSessionID string, compat responsesCompat) (*jsObject, error) {
	input, requestTools, err := renderResponsesTranscriptFor(model, context, compat, nil, openAIToolCallProviders)
	if err != nil {
		return nil, err
	}
	body := newJSObject().set("model", model.ID).set("store", false).set("stream", true).set("input", input).
		set("text", newJSObject().set("verbosity", "low")).
		set("include", []any{"reasoning.encrypted_content"})
	if cacheSessionID != "" {
		body.set("prompt_cache_key", cacheSessionID)
	}
	body.set("tool_choice", "auto").set("parallel_tool_calls", true)
	if options.maxTokens > 0 && compat.supportsMaxOutputTokens {
		body.set("max_output_tokens", float64(max(options.maxTokens, openAIResponsesMinOutputTokens)))
	}
	if options.Temperature != nil {
		body.set("temperature", *options.Temperature)
	}
	if len(requestTools) > 0 {
		body.set("tools", responsesTools(requestTools, compat, false))
	}
	if options.reasoningEffort != "" {
		effort := resolveCodexReasoningEffort(model, options.reasoningEffort)
		if effort != nil {
			body.set("reasoning", newJSObject().set("effort", *effort).set("summary", "auto"))
		}
	} else if model.Reasoning {
		if off, present := model.ThinkingLevelMap["off"]; !present || off != nil {
			effort := "none"
			if off != nil {
				effort = *off
			}
			body.set("reasoning", newJSObject().set("effort", effort))
		}
	}
	return body, nil
}

// resolveCodexReasoningEffort is resolveReasoningEffort; nil means "send no
// reasoning field".
func resolveCodexReasoningEffort(model *piModel, reasoningEffort string) *string {
	if reasoningEffort == "none" {
		if off, present := model.ThinkingLevelMap["off"]; present && off == nil {
			return nil
		} else if present && off != nil {
			return off
		}
		effort := "none"
		return &effort
	}
	if model.ThinkingLevelMap != nil {
		if mapped, present := model.ThinkingLevelMap[reasoningEffort]; present && mapped != nil {
			return mapped
		}
	}
	effort := reasoningEffort
	return &effort
}

// codexErrorMessage is parseErrorResponse plus the friendly usage-limit text,
// as an error value (pi-ai throws Error(info.friendlyMessage || info.message)).
func codexErrorMessage(failure *httpFailure) string {
	raw := failure.body
	message := raw
	if message == "" {
		message = failure.statusText
	}
	if message == "" {
		message = "Request failed"
	}
	friendly := ""
	if parsed, err := jsonParse(raw); err == nil {
		if errorValue, ok := anyField(parsed, "error"); ok && jsTruthy(errorValue) {
			code, _ := strField(errorValue, "code")
			if code == "" {
				code, _ = strField(errorValue, "type")
			}
			lowerCode := strings.ToLower(code)
			if strings.Contains(lowerCode, "usage_limit_reached") || strings.Contains(lowerCode, "usage_not_included") ||
				strings.Contains(lowerCode, "rate_limit_exceeded") || failure.status == 429 {
				plan := ""
				if planType, ok := strField(errorValue, "plan_type"); ok && planType != "" {
					plan = " (" + strings.ToLower(planType) + " plan)"
				}
				when := ""
				if resetsAt, ok := numField(errorValue, "resets_at"); ok && resetsAt > 0 {
					minutes := int64(math.Round((resetsAt*1000 - float64(time.Now().UnixMilli())) / 60000))
					if minutes < 0 {
						minutes = 0
					}
					when = fmt.Sprintf(" Try again in ~%d min.", minutes)
				}
				friendly = strings.TrimSpace("You have hit your ChatGPT usage limit" + plan + "." + when)
			}
			if text, ok := strField(errorValue, "message"); ok && text != "" {
				message = text
			} else if friendly != "" {
				message = friendly
			}
		}
	}
	if friendly != "" {
		return friendly
	}
	return message
}
