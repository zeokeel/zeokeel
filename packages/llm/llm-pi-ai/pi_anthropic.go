// Go-only port of pi-ai 1.7.0 api/anthropic-messages.js: the Anthropic
// Messages protocol — request building (system prompt, cache control,
// betas, thinking/effort, native tool changes, history conversion, the
// Claude Code OAuth request shape for `sk-ant-oat` tokens) and SSE stream
// parsing, plus the SDK's workload identity federation exchange
// (pi_anthropic_federation.go). Not ported: message threads,
// strict-tool-limit fallback, input-transformation diagnostics and cost.

package llmpiai

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"regexp"
	"strings"
)

const anthropicVersion = "2023-06-01"

// Claude Code stealth mode: pi-ai's Anthropic protocol sends an OAuth token
// (`sk-ant-oat…`, the token the subscription sign-in stores) with the
// `claude-cli` identity instead of the api-key auth, and renames the tools it
// knows to Claude Code's canonical casing on the way out and back.
const (
	anthropicClaudeCodeVersion = "2.1.322"
	anthropicClaudeCodePrompt  = "You are Claude Code, Anthropic's official CLI for Claude."
	anthropicClaudeCodeBeta    = "claude-code-20250219"
	anthropicOAuthBeta         = "oauth-2025-04-20"
)

// anthropicClaudeCodeTools is claudeCodeTools (Claude Code 2.x names).
var anthropicClaudeCodeTools = []string{
	"Read", "Write", "Edit", "Bash", "Grep", "Glob", "AskUserQuestion",
	"EnterPlanMode", "ExitPlanMode", "KillShell", "NotebookEdit", "Skill",
	"Task", "TaskOutput", "TodoWrite", "WebFetch", "WebSearch",
}

// isAnthropicOAuthToken is isOAuthToken.
func isAnthropicOAuthToken(apiKey *string) bool {
	return apiKey != nil && strings.Contains(*apiKey, "sk-ant-oat")
}

// toClaudeCodeName is toClaudeCodeName: the canonical casing when the name
// matches a Claude Code tool case-insensitively, else unchanged.
func toClaudeCodeName(name string) string {
	lower := strings.ToLower(name)
	for _, tool := range anthropicClaudeCodeTools {
		if strings.ToLower(tool) == lower {
			return tool
		}
	}
	return name
}

// fromClaudeCodeName is fromClaudeCodeName: the declared tool's own spelling
// when one matches case-insensitively, else the name as received.
func fromClaudeCodeName(name string, tools []piTool) string {
	lower := strings.ToLower(name)
	for _, tool := range tools {
		if strings.ToLower(tool.Name) == lower {
			return tool.Name
		}
	}
	return name
}

// anthropicToolName is the outbound name for a tool (OAuth renames only).
func anthropicToolName(name string, oauth bool) string {
	if oauth {
		return toClaudeCodeName(name)
	}
	return name
}

// anthropicCompat is getAnthropicCompat(model).
type anthropicCompat struct {
	supportsEagerToolInputStreaming, supportsLongCacheRetention bool
	sendSessionAffinityHeaders                                  bool
	sessionAffinityFormat                                       string
	supportsCacheControlOnTools, supportsTemperature            bool
	allowEmptySignature, supportsStrictTools                    bool
	supportsMidConvoSystemMessages, supportsMidConvoToolChanges bool
}

func anthropicCompatOf(model *piModel) anthropicCompat {
	isOpenRouter := model.Provider == "openrouter" || strings.Contains(model.BaseURL, "openrouter.ai")
	boolOr := func(field string, fallback bool) bool {
		if b := model.compatBool(field); b != nil {
			return *b
		}
		return fallback
	}
	c := anthropicCompat{
		supportsEagerToolInputStreaming: boolOr("supportsEagerToolInputStreaming", true),
		supportsLongCacheRetention:      boolOr("supportsLongCacheRetention", true),
		sendSessionAffinityHeaders:      boolOr("sendSessionAffinityHeaders", isOpenRouter),
		supportsCacheControlOnTools:     boolOr("supportsCacheControlOnTools", true),
		supportsTemperature:             boolOr("supportsTemperature", true),
		allowEmptySignature:             boolOr("allowEmptySignature", false),
		supportsStrictTools:             boolOr("supportsStrictTools", false),
		supportsMidConvoSystemMessages:  boolOr("supportsMidConvoSystemMessages", false),
		supportsMidConvoToolChanges:     boolOr("supportsMidConvoToolChanges", false),
	}
	c.sessionAffinityFormat = model.compatString("sessionAffinityFormat")
	if c.sessionAffinityFormat == "" && isOpenRouter {
		c.sessionAffinityFormat = "openrouter"
	}
	return c
}

// anthropicOptions is the stream() option bag streamSimple builds.
type anthropicOptions struct {
	piStreamOptions
	maxTokens            int
	thinkingEnabled      bool
	effort               string
	thinkingBudgetTokens float64
}

// streamAnthropicMessages is anthropic-messages.js streamSimple.
func streamAnthropicMessages(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
	if !anthropicHasAuth(options) && anthropicFederationConfig(model, options.APIKey, options.Headers, options.Env) == nil {
		return setupError(model, fmt.Errorf("No API key for provider: %s", model.Provider), options.Signal)
	}
	opts := anthropicOptions{piStreamOptions: options, maxTokens: buildBaseMaxTokens(model, messages, options)}
	if options.Reasoning == "" {
		return anthropicStream(client, model, messages, opts)
	}
	opts.thinkingEnabled = true
	if model.compatTrue("forceAdaptiveThinking") {
		opts.effort = anthropicEffort(model, options.Reasoning)
		return anthropicStream(client, model, messages, opts)
	}
	base := opts.maxTokens
	adjusted, budget := adjustMaxTokensForThinking(&base, model.MaxTokens, options.Reasoning, options.ThinkingBudgets)
	opts.maxTokens = clampMaxTokensToContext(model, messages, adjusted)
	opts.thinkingBudgetTokens = min(budget, max(0, float64(opts.maxTokens-1024)))
	return anthropicStream(client, model, messages, opts)
}

func anthropicHasAuth(options piStreamOptions) bool {
	return anthropicHasAuthValues(options.APIKey, options.Headers)
}

// anthropicHasAuthValues is hasRequestAuth.
func anthropicHasAuthValues(apiKey *string, headers *headerList) bool {
	return (apiKey != nil && *apiKey != "") || headerPresent(headers, "authorization") ||
		headerPresent(headers, "x-api-key") || headerPresent(headers, "cf-aig-authorization")
}

// anthropicEffort is mapThinkingLevelToEffort.
func anthropicEffort(model *piModel, level string) string {
	if model.ThinkingLevelMap != nil {
		if mapped := model.ThinkingLevelMap[level]; mapped != nil {
			return *mapped
		}
	}
	switch level {
	case "minimal", "low":
		return "low"
	case "medium":
		return "medium"
	}
	return "high"
}

func anthropicStream(client *http.Client, model *piModel, context []*piMessage, options anthropicOptions) iter.Seq[piEvent] {
	return func(yield func(piEvent) bool) {
		compat := anthropicCompatOf(model)
		normalized := resolveTranscript(context, compat.supportsMidConvoSystemMessages)
		currentTools := getCurrentTools(normalized)
		output := emptyAssistant(model, "pending")
		federatedToken := ""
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
			output.ErrorMessage = strPtr(withCauseDetail(err))
			push(piEvent{Type: "error", Message: output})
		}
		retention := resolveCacheRetention(options.CacheRetention)
		sessionID := options.SessionID
		if retention == "none" {
			sessionID = ""
		}
		oauth := isAnthropicOAuthToken(options.APIKey)
		federation := anthropicFederationConfig(model, options.APIKey, options.Headers, options.Env)
		if federation != nil {
			// Workload identity federation authenticates with an exchanged
			// access token; the exchange happens before the request is built.
			token, err := anthropicFederatedToken(federation, model.BaseURL, client)
			if err != nil {
				fail(err)
				return
			}
			federatedToken = token
		}
		var headers *headerList
		if oauth {
			// The OAuth client carries the Claude Code identity headers in
			// place of the pi identity headers (and no session affinity).
			headers = newHeaderList().set("User-Agent", "claude-cli/"+anthropicClaudeCodeVersion).
				set("accept", "application/json").
				set("anthropic-dangerous-direct-browser-access", "true").
				set("x-app", "cli")
		} else {
			headers = newHeaderList().set("User-Agent", userAgent()).set("accept", "application/json").
				set("anthropic-dangerous-direct-browser-access", "true")
			if sessionID != "" && compat.sendSessionAffinityHeaders {
				name := "x-session-affinity"
				if compat.sessionAffinityFormat == "openrouter" {
					name = "x-session-id"
				}
				headers.set(name, sessionID)
			}
		}
		headers.mergeMap(model.Headers)
		if model.Provider == "github-copilot" {
			headers.merge(buildCopilotDynamicHeaders(normalized))
		}
		headers.merge(options.Headers)
		params, betas, thinkingLevel := anthropicParams(model, normalized, options, retention, oauth, federation != nil)
		if thinkingLevel != "" {
			output.ProviderThinkingLevel = strPtr(thinkingLevel)
		}
		request := newHeaderList().set("Content-Type", "application/json").set("anthropic-version", anthropicVersion)
		if federation != nil {
			request.set("Authorization", "Bearer "+federatedToken)
		} else if oauth {
			// The OAuth client is built with `authToken`: the SDK sends the
			// token as a bearer and no api-key header.
			request.set("Authorization", "Bearer "+*options.APIKey)
		} else if options.APIKey != nil && *options.APIKey != "" {
			// Copilot's Anthropic endpoint takes the token as a bearer (pi-ai
			// builds the SDK client with `authToken` and no api key there).
			if model.Provider == "github-copilot" {
				request.set("Authorization", "Bearer "+*options.APIKey)
			} else {
				request.set("X-Api-Key", *options.APIKey)
			}
		}
		request.merge(headers)
		if len(betas) > 0 {
			request.set("anthropic-beta", strings.Join(betas, ","))
		}
		if options.Signal != nil && options.Signal.Err() != nil {
			fail(&piError{message: "This operation was aborted"})
			return
		}
		// pi-ai calls `client.beta.messages.create`, and the beta resource of
		// @anthropic-ai/sdk carries `?beta=true` in its path.
		response, err := postStream(client, options.Signal, options.TimeoutMs, strings.TrimRight(model.BaseURL, "/")+"/v1/messages?beta=true", request, params)
		if err != nil {
			fail(anthropicSDKError(err))
			return
		}
		defer response.Body.Close()
		push(piEvent{Type: "start"})
		type openBlock struct {
			index int
			tool  bool
		}
		open := map[int]openBlock{}
		sawStart, sawStop := false, false
		var streamErr error
		readErr := readSSE(response.Body, func(ev sseEvent) bool {
			if stopped {
				return false
			}
			if aborted(options.Signal) {
				streamErr = &piError{message: "Request was aborted"}
				return false
			}
			if ev.event == "error" {
				streamErr = &piError{message: ev.data}
				return false
			}
			switch ev.event {
			case "message_start", "message_delta", "message_stop", "content_block_start", "content_block_delta", "content_block_stop":
			default:
				return true
			}
			event, err := parseJSONWithRepair(ev.data)
			if err != nil {
				streamErr = &piError{message: fmt.Sprintf("Could not parse Anthropic SSE event %s: %s; data=%s; raw=%s", ev.event, err.Error(), ev.data, "event: "+ev.event+"\\ndata: "+ev.data)}
				return false
			}
			kind, _ := strField(event, "type")
			switch kind {
			case "message_start":
				sawStart = true
				message := objField(event, "message")
				if id, ok := strField(message, "id"); ok {
					output.ResponseID = strPtr(id)
				}
				if responseModel, ok := strField(message, "model"); ok && responseModel != model.ID {
					output.ResponseModel = strPtr(responseModel)
				}
				usage := objField(message, "usage")
				output.Usage.Input = int(numOr(usage, "input_tokens"))
				output.Usage.Output = int(numOr(usage, "output_tokens"))
				output.Usage.CacheRead = int(numOr(usage, "cache_read_input_tokens"))
				output.Usage.CacheWrite = int(numOr(usage, "cache_creation_input_tokens"))
				output.Usage.TotalTokens = output.Usage.Input + output.Usage.Output + output.Usage.CacheRead + output.Usage.CacheWrite
			case "message_stop":
				sawStop = true
			case "content_block_start":
				index, _ := numField(event, "index")
				block := objField(event, "content_block")
				blockType, _ := strField(block, "type")
				switch blockType {
				case "fallback":
					if len(output.Content) > 0 {
						streamErr = &piError{message: "Anthropic performed an unsupported mid-output model fallback"}
						return false
					}
				case "text":
					text, _ := strField(block, "text")
					output.Content = append(output.Content, piContent{Type: piText, Text: text})
					open[int(index)] = openBlock{index: len(output.Content) - 1}
					push(piEvent{Type: "text_start", ContentIndex: len(output.Content) - 1})
				case "thinking":
					thinking, _ := strField(block, "thinking")
					signature, _ := strField(block, "signature")
					output.Content = append(output.Content, piContent{Type: piThinking, Thinking: thinking, ThinkingSignature: strPtr(signature)})
					open[int(index)] = openBlock{index: len(output.Content) - 1}
					push(piEvent{Type: "thinking_start", ContentIndex: len(output.Content) - 1})
				case "redacted_thinking":
					data, _ := strField(block, "data")
					output.Content = append(output.Content, piContent{Type: piThinking, Thinking: "[Reasoning redacted]", ThinkingSignature: strPtr(data), Redacted: boolPtr(true)})
					open[int(index)] = openBlock{index: len(output.Content) - 1}
					push(piEvent{Type: "thinking_start", ContentIndex: len(output.Content) - 1})
				case "tool_use":
					id, _ := strField(block, "id")
					name, _ := strField(block, "name")
					if oauth {
						name = fromClaudeCodeName(name, currentTools)
					}
					args := objField(block, "input")
					if args == nil {
						args = newJSObject()
					}
					output.Content = append(output.Content, piContent{Type: piToolCall, ID: id, Name: name, Arguments: args})
					open[int(index)] = openBlock{index: len(output.Content) - 1, tool: true}
					push(piEvent{Type: "toolcall_start", ContentIndex: len(output.Content) - 1, ToolID: id, ToolName: name})
				}
			case "content_block_delta":
				index, _ := numField(event, "index")
				o, ok := open[int(index)]
				delta := objField(event, "delta")
				deltaType, _ := strField(delta, "type")
				if !ok {
					return true
				}
				block := &output.Content[o.index]
				switch deltaType {
				case "text_delta":
					if block.Type == piText {
						text, _ := strField(delta, "text")
						block.Text += text
						push(piEvent{Type: "text_delta", ContentIndex: o.index, Delta: text})
					}
				case "thinking_delta":
					if block.Type == piThinking {
						text, _ := strField(delta, "thinking")
						block.Thinking += text
						push(piEvent{Type: "thinking_delta", ContentIndex: o.index, Delta: text})
					}
				case "input_json_delta":
					if block.Type == piToolCall && o.tool {
						text, _ := strField(delta, "partial_json")
						block.partialJSON += text
						push(piEvent{Type: "toolcall_delta", ContentIndex: o.index, Delta: text})
					}
				case "signature_delta":
					if block.Type == piThinking {
						signature, _ := strField(delta, "signature")
						current := ""
						if block.ThinkingSignature != nil {
							current = *block.ThinkingSignature
						}
						block.ThinkingSignature = strPtr(current + signature)
					}
				}
			case "content_block_stop":
				index, _ := numField(event, "index")
				o, ok := open[int(index)]
				delete(open, int(index))
				if !ok {
					return true
				}
				block := &output.Content[o.index]
				switch {
				case block.Type == piText:
					push(piEvent{Type: "text_end", ContentIndex: o.index, Content: block.Text})
				case block.Type == piThinking:
					push(piEvent{Type: "thinking_end", ContentIndex: o.index, Content: block.Thinking})
				case block.Type == piToolCall && o.tool:
					args, argsErr := parseToolCallArguments(block.partialJSON)
					block.Arguments, block.ArgumentsError, block.partialJSON = args, argsErr, ""
					call := *block
					push(piEvent{Type: "toolcall_end", ContentIndex: o.index, ToolCall: &call})
				}
			case "message_delta":
				delta := objField(event, "delta")
				if reason, ok := anyField(delta, "stop_reason"); ok && jsTruthy(reason) {
					stop, message, err := anthropicStopReason(reason, objField(delta, "stop_details"))
					if err != nil {
						streamErr = err
						return false
					}
					output.StopReason = stop
					if message != "" {
						output.ErrorMessage = strPtr(message)
					}
				}
				if usage := objField(event, "usage"); usage != nil {
					if v, ok := numField(usage, "input_tokens"); ok {
						output.Usage.Input = int(v)
					}
					if v, ok := numField(usage, "output_tokens"); ok {
						output.Usage.Output = int(v)
					}
					if v, ok := numField(usage, "cache_read_input_tokens"); ok {
						output.Usage.CacheRead = int(v)
					}
					if v, ok := numField(usage, "cache_creation_input_tokens"); ok {
						output.Usage.CacheWrite = int(v)
					}
				}
				output.Usage.TotalTokens = output.Usage.Input + output.Usage.Output + output.Usage.CacheRead + output.Usage.CacheWrite
			}
			return !stopped
		})
		if stopped {
			return
		}
		if streamErr == nil && readErr != nil {
			if aborted(options.Signal) {
				streamErr = &piError{message: "Request was aborted"}
			} else {
				streamErr = &piError{message: "terminated", cause: readErr}
			}
		}
		if streamErr == nil && sawStart && !sawStop {
			streamErr = &piError{message: "Anthropic stream ended before message_stop"}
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
			fail(&piError{message: "Anthropic stream ended without a stop reason"})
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

// anthropicSDKError maps a postStream failure the way @anthropic-ai/sdk
// reports it: `${status} ${JSON.stringify(body)}` (or the raw text).
func anthropicSDKError(err error) error {
	var failure *httpFailure
	if !errors.As(err, &failure) {
		return err
	}
	status := failure.status
	parsed, parseErr := jsonParse(failure.body)
	if parseErr != nil || failure.body == "" {
		return openAIAPIError(&status, undefinedValue{}, failure.body)
	}
	return openAIAPIError(&status, parsed, "")
}

// anthropicStopReason is anthropic-messages.js mapStopReason.
func anthropicStopReason(reason any, details *jsObject) (string, string, error) {
	s, _ := reason.(string)
	switch s {
	case "end_turn", "pause_turn", "stop_sequence":
		return "stop", "", nil
	case "max_tokens":
		return "length", "", nil
	case "tool_use":
		return "toolUse", "", nil
	case "refusal":
		if explanation, ok := strField(details, "explanation"); ok && explanation != "" {
			return "error", explanation, nil
		}
		return "error", "The model refused to complete the request", nil
	case "sensitive":
		return "error", "Provider stopped with: sensitive", nil
	}
	if _, ok := reason.(string); !ok {
		s = jsStringify(reason)
	}
	return "", "", &piError{message: "Unhandled stop reason: " + s}
}

var anthropicToolIDChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func anthropicToolCallID(id string, _ *piModel, _ *piMessage) string {
	return jsSlice(anthropicToolIDChars.ReplaceAllString(id, "_"), 64)
}

// anthropicParams is anthropic-messages.js buildParams (the request body,
// the beta features, and the provider thinking level it records).
func anthropicParams(model *piModel, context []*piMessage, options anthropicOptions, retention string, oauth, federated bool) (*jsObject, []string, string) {
	compat := anthropicCompatOf(model)
	var cacheControl *jsObject
	if retention != "none" {
		cacheControl = newJSObject().set("type", "ephemeral")
		if retention == "long" && compat.supportsLongCacheRetention {
			cacheControl.set("ttl", "1h")
		}
	}
	var initial *piMessage
	if len(context) > 0 && context[0].Role == roleSystem {
		initial = context[0]
	}
	transformed := transformMessages(context, model, anthropicToolCallID)
	conversation := transformed
	if initial != nil {
		conversation = transformed[1:]
	}
	var initialTools []piTool
	if initial != nil {
		initialTools = initial.ToolsAdded
	}
	nativeToolChanges := compat.supportsMidConvoSystemMessages && compat.supportsMidConvoToolChanges && len(initialTools) > 0
	offNull := false
	if model.ThinkingLevelMap != nil {
		if v, present := model.ThinkingLevelMap["off"]; present && v == nil {
			offNull = true
		}
	}
	thinkingDisabled := model.Reasoning && !options.thinkingEnabled && !offNull
	effortMessages := model.compatTrue("supportsMidConvoEffort") && !thinkingDisabled
	convertDefs := func(tools []piTool) []any {
		return anthropicTools(tools, compat.supportsEagerToolInputStreaming, nil, oauth)
	}
	managed := ""
	if effortMessages {
		managed = model.Provider
	}
	var toolDefs func([]piTool) []any
	if nativeToolChanges {
		toolDefs = convertDefs
	}
	messages, levels := anthropicMessages(conversation, cacheControl, compat.allowEmptySignature, managed, toolDefs, oauth)
	activeEffort := options.effort
	if activeEffort == "" {
		activeEffort = "high"
	}
	betas := anthropicBetas(model, context, options, nativeToolChanges, oauth, federated)
	if effortMessages {
		messages = insertThinkingLevelMessages(messages, levels, activeEffort)
	}
	maxTokens := options.maxTokens
	if maxTokens == 0 {
		maxTokens = model.MaxTokens
	}
	params := newJSObject().set("model", model.ID).set("messages", messages).set("max_tokens", float64(maxTokens)).set("stream", true)
	initialText := ""
	if initial != nil {
		initialText = systemMessageText(initial)
	}
	if oauth {
		// For OAuth tokens the Claude Code identity must lead the system
		// prompt; the harness's own system text follows as a second block.
		identity := newJSObject().set("type", "text").set("text", anthropicClaudeCodePrompt)
		if cacheControl != nil {
			identity.set("cache_control", cacheControl)
		}
		system := []any{identity}
		if initialText != "" {
			block := newJSObject().set("type", "text").set("text", sanitizeSurrogates(initialText))
			if cacheControl != nil {
				block.set("cache_control", cacheControl)
			}
			system = append(system, block)
		}
		params.set("system", system)
	} else if initialText != "" {
		system := newJSObject().set("type", "text").set("text", initialText)
		if cacheControl != nil {
			system.set("cache_control", cacheControl)
		}
		params.set("system", []any{system})
	}
	if options.Temperature != nil && !options.thinkingEnabled && !model.compatTrue("supportsMidConvoEffort") && compat.supportsTemperature {
		params.set("temperature", *options.Temperature)
	}
	var toolCache *jsObject
	if compat.supportsCacheControlOnTools {
		toolCache = cacheControl
	}
	if nativeToolChanges {
		defs := anthropicTools(initialTools, compat.supportsEagerToolInputStreaming, toolCache, oauth)
		placeholder := newJSObject().set("name", "__pi_deferred_placeholder__").
			set("description", "Reserved placeholder. Never available. Never call this.").
			set("input_schema", newJSObject().set("type", "object").set("properties", newJSObject()).set("required", []any{})).
			set("defer_loading", true)
		params.set("tools", append(defs, placeholder))
	} else if tools := getCurrentTools(context); len(tools) > 0 {
		params.set("tools", anthropicTools(tools, compat.supportsEagerToolInputStreaming, toolCache, oauth))
	}
	switch {
	case thinkingDisabled:
		params.set("thinking", newJSObject().set("type", "disabled"))
	case effortMessages:
		params.set("thinking", newJSObject().set("type", "adaptive").set("display", "summarized").
			set("block_binding", newJSObject().set("prefix_mismatch_behavior", "drop_block")))
		params.set("output_config", newJSObject().set("effort", "low"))
	case model.Reasoning && options.thinkingEnabled:
		if model.compatTrue("forceAdaptiveThinking") {
			params.set("thinking", newJSObject().set("type", "adaptive").set("display", "summarized"))
			if options.effort != "" {
				params.set("output_config", newJSObject().set("effort", options.effort))
			}
		} else {
			budget := options.thinkingBudgetTokens
			if budget == 0 {
				budget = 1024
			}
			params.set("thinking", newJSObject().set("type", "enabled").set("budget_tokens", budget).set("display", "summarized"))
		}
	}
	if fallbacks, ok := model.compatValue("allowedFallbackModels"); ok {
		if list, ok := fallbacks.([]any); ok && len(list) > 0 {
			out := make([]any, len(list))
			for i, f := range list {
				name, _ := strField(f, "model")
				out[i] = newJSObject().set("model", name)
			}
			params.set("fallbacks", out)
		}
	}
	thinkingLevel := ""
	if effortMessages {
		thinkingLevel = activeEffort
	}
	return params, betas, thinkingLevel
}

// anthropicBetas is getBetaFeatures (no message threads).
func anthropicBetas(model *piModel, context []*piMessage, options anthropicOptions, nativeToolChanges, oauth, federated bool) []string {
	configured := ""
	found := false
	for _, name := range sortedKeys(model.Headers) {
		if strings.ToLower(name) == "anthropic-beta" {
			configured, found = model.Headers[name], true
		}
	}
	if v, ok := options.Headers.get("anthropic-beta"); ok {
		configured, found = v, true
	}
	var features []string
	add := func(list ...string) {
		for _, f := range list {
			duplicate := false
			for _, existing := range features {
				if existing == f {
					duplicate = true
				}
			}
			if !duplicate {
				features = append(features, f)
			}
		}
	}
	if found {
		for _, f := range strings.Split(configured, ",") {
			if f = strings.TrimSpace(f); f != "" {
				add(f)
			}
		}
		return features
	}
	compat := anthropicCompatOf(model)
	if oauth {
		add(anthropicClaudeCodeBeta, anthropicOAuthBeta)
	}
	if len(getCurrentTools(context)) > 0 && !compat.supportsEagerToolInputStreaming {
		add("fine-grained-tool-streaming-2025-05-14")
	}
	if model.Reasoning && options.thinkingEnabled && !model.compatTrue("forceAdaptiveThinking") {
		add("interleaved-thinking-2025-05-14")
	}
	if fallbacks, ok := model.compatValue("allowedFallbackModels"); ok {
		if list, ok := fallbacks.([]any); ok && len(list) > 0 {
			add("server-side-fallback-2026-07-01")
		}
	}
	if model.compatTrue("supportsMidConvoEffort") {
		add("mid-conversation-output-config-2026-07-01", "thinking-binding-controls-2026-08-01")
	}
	if nativeToolChanges {
		add("inline-tools-2026-09-15")
	}
	if federated {
		// The SDK's client adds the OAuth beta for a federated auth token.
		add(anthropicOAuthBeta)
	}
	return features
}

// anthropicTools is anthropic-messages.js convertTools without strict
// sampling (DSH tools declare no constrained sampling).
func anthropicTools(tools []piTool, eager bool, cacheControl *jsObject, oauth bool) []any {
	out := make([]any, len(tools))
	for i, tool := range tools {
		schema, _ := jsParse(tool.Parameters)
		input := newJSObject().set("type", "object")
		if v, ok := anyField(schema, "properties"); ok && v != nil {
			input.set("properties", v)
		} else {
			input.set("properties", newJSObject())
		}
		if v, ok := anyField(schema, "required"); ok && v != nil {
			input.set("required", v)
		} else {
			input.set("required", []any{})
		}
		for _, key := range []string{"additionalProperties", "$schema", "$defs", "definitions"} {
			if v, ok := anyField(schema, key); ok {
				input.set(key, v)
			}
		}
		def := newJSObject().set("name", anthropicToolName(tool.Name, oauth)).set("description", tool.Description)
		if eager {
			def.set("eager_input_streaming", true)
		}
		def.set("input_schema", input)
		if cacheControl != nil && i == len(tools)-1 {
			def.set("cache_control", cacheControl)
		}
		out[i] = def
	}
	return out
}

func anthropicImage(c piContent) *jsObject {
	return newJSObject().set("type", "image").set("source",
		newJSObject().set("type", "base64").set("media_type", c.MimeType).set("data", c.Data))
}

// anthropicToolResultContent is convertContentBlocks.
func anthropicToolResultContent(content []piContent) any {
	hasImages := false
	for _, c := range content {
		if c.Type == piImage {
			hasImages = true
		}
	}
	if !hasImages {
		texts := make([]string, 0, len(content))
		for _, c := range content {
			texts = append(texts, c.Text)
		}
		return strings.Join(texts, "\n")
	}
	var blocks []any
	hasText := false
	for _, c := range content {
		if c.Type == piText {
			hasText = true
			blocks = append(blocks, newJSObject().set("type", "text").set("text", c.Text))
		} else {
			blocks = append(blocks, anthropicImage(c))
		}
	}
	if !hasText {
		blocks = append([]any{newJSObject().set("type", "text").set("text", "(see attached image)")}, blocks...)
	}
	return blocks
}

// anthropicMessages is anthropic-messages.js convertMessages.
func anthropicMessages(messages []*piMessage, cacheControl *jsObject, allowEmptySignature bool, managedProvider string, toolDefs func([]piTool) []any, oauth bool) ([]any, map[int]string) {
	params := []any{}
	levels := map[int]string{}
	var pending []any
	flush := func() {
		params = append(params, pending...)
		pending = nil
	}
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		switch msg.Role {
		case roleSystem:
			var blocks []any
			if msg.SystemText != "" {
				blocks = append(blocks, newJSObject().set("type", "text").set("text", msg.SystemText))
			}
			if toolDefs != nil {
				redefined := map[string]bool{}
				for _, t := range msg.ToolsAdded {
					redefined[t.Name] = true
				}
				for _, name := range msg.ToolsRemoved {
					if redefined[name] {
						continue
					}
					blocks = append(blocks, newJSObject().set("type", "tool_removal").
						set("tool", newJSObject().set("type", "tool_reference").set("name", anthropicToolName(name, oauth))))
				}
				for _, def := range toolDefs(msg.ToolsAdded) {
					blocks = append(blocks, newJSObject().set("type", "tool_addition").
						set("tool", newJSObject().set("type", "tool_definition").set("definition", def)))
				}
			}
			if len(blocks) > 0 {
				pending = append(pending, newJSObject().set("role", "system").set("content", blocks))
			}
		case roleUser:
			if msg.UserText != nil {
				if strings.TrimSpace(*msg.UserText) != "" {
					params = append(params, newJSObject().set("role", "user").set("content", *msg.UserText))
				}
				continue
			}
			var blocks []any
			for _, item := range msg.Content {
				if item.Type == piText {
					if strings.TrimSpace(item.Text) == "" {
						continue
					}
					blocks = append(blocks, newJSObject().set("type", "text").set("text", item.Text))
				} else {
					blocks = append(blocks, anthropicImage(item))
				}
			}
			if len(blocks) == 0 {
				continue
			}
			params = append(params, newJSObject().set("role", "user").set("content", blocks))
		case roleAssistant:
			var blocks []any
			for _, block := range msg.Content {
				switch block.Type {
				case piText:
					if strings.TrimSpace(block.Text) == "" {
						continue
					}
					blocks = append(blocks, newJSObject().set("type", "text").set("text", block.Text))
				case piThinking:
					signature := ""
					if block.ThinkingSignature != nil {
						signature = *block.ThinkingSignature
					}
					if block.Redacted != nil && *block.Redacted {
						data := any(undefinedValue{})
						if block.ThinkingSignature != nil {
							data = signature
						}
						blocks = append(blocks, newJSObject().set("type", "redacted_thinking").set("data", data))
						continue
					}
					hasSignature := strings.TrimSpace(signature) != ""
					if strings.TrimSpace(block.Thinking) == "" && !hasSignature {
						continue
					}
					switch {
					case !hasSignature && allowEmptySignature:
						blocks = append(blocks, newJSObject().set("type", "thinking").set("thinking", block.Thinking).set("signature", ""))
					case !hasSignature:
						blocks = append(blocks, newJSObject().set("type", "text").set("text", block.Thinking))
					default:
						blocks = append(blocks, newJSObject().set("type", "thinking").set("thinking", block.Thinking).set("signature", signature))
					}
				case piToolCall:
					args := block.Arguments
					if args == nil {
						args = newJSObject()
					}
					blocks = append(blocks, newJSObject().set("type", "tool_use").set("id", block.ID).
						set("name", anthropicToolName(block.Name, oauth)).set("input", args))
				}
			}
			if len(blocks) == 0 {
				continue
			}
			flush()
			index := len(params)
			params = append(params, newJSObject().set("role", "assistant").set("content", blocks))
			if managedProvider != "" && msg.API == "anthropic-messages" && msg.Provider == managedProvider && msg.ProviderThinkingLevel != nil {
				switch *msg.ProviderThinkingLevel {
				case "low", "medium", "high", "xhigh", "max":
					levels[index] = *msg.ProviderThinkingLevel
				}
			}
		case roleToolResult:
			var results, errorImages []any
			j := i
			for ; j < len(messages) && messages[j].Role == roleToolResult; j++ {
				tool := messages[j]
				content := tool.Content
				var images []piContent
				if tool.IsError {
					for _, c := range content {
						if c.Type == piImage {
							images = append(images, c)
						}
					}
				}
				if len(images) > 0 {
					content = replaceImagesWithPlaceholder(content, "(image attached after the tool results)")
				}
				results = append(results, newJSObject().set("type", "tool_result").set("tool_use_id", tool.ToolCallID).
					set("content", anthropicToolResultContent(content)).set("is_error", tool.IsError))
				if len(images) > 0 {
					errorImages = append(errorImages, newJSObject().set("type", "text").
						set("text", fmt.Sprintf("Images from the error result of tool call %s (%s):", tool.ToolCallID, tool.ToolName)))
					for _, img := range images {
						errorImages = append(errorImages, anthropicImage(img))
					}
				}
			}
			i = j - 1
			params = append(params, newJSObject().set("role", "user").set("content", append(results, errorImages...)))
		}
	}
	flush()
	if cacheControl != nil && len(params) > 0 {
		last := params[len(params)-1].(*jsObject)
		role, _ := strField(last, "role")
		if role == "user" || role == "system" {
			content, _ := last.get("content")
			switch c := content.(type) {
			case []any:
				if len(c) > 0 {
					lastBlock := c[len(c)-1].(*jsObject)
					switch kind, _ := strField(lastBlock, "type"); kind {
					case "text", "image", "tool_result", "tool_addition", "tool_removal":
						lastBlock.set("cache_control", cacheControl)
					}
				}
			case string:
				last.set("content", []any{newJSObject().set("type", "text").set("text", c).set("cache_control", cacheControl)})
			}
		}
	}
	return params, levels
}

// insertThinkingLevelMessages interleaves the per-turn effort markers.
func insertThinkingLevelMessages(messages []any, levels map[int]string, active string) []any {
	var out []any
	for i, m := range messages {
		if effort, ok := levels[i]; ok {
			out = append(out, newJSObject().set("role", "system").set("content", []any{}).set("output_config", newJSObject().set("effort", effort)))
		}
		out = append(out, m)
	}
	return append(out, newJSObject().set("role", "system").set("content", []any{}).set("output_config", newJSObject().set("effort", active)))
}

var _ = context.Background
