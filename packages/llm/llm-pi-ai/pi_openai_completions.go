// Go-only port of pi-ai 1.7.0 api/openai-completions.js (+
// openai-completions-reasoning.js): the OpenAI-compatible Chat Completions
// protocol — request building (compat detection, thinking formats, cache
// control, tool conversion, history conversion) and SSE stream parsing.
// Not ported: grammar ("custom") tools, GitHub Copilot dynamic headers,
// OpenRouter reported cost / native finish reasons, vendor gateway routing,
// sampling-parameter presets, and the OpenAI SDK's x-stainless-* headers.

package llmpiai

import (
	"context"
	"fmt"
	"iter"
	"net/http"
	"regexp"
	"strings"
)

// completionsCompat is getCompat(model) for openai-completions.
type completionsCompat struct {
	supportsStore, supportsDeveloperRole, supportsReasoningEffort       bool
	supportsUsageInStreaming, supportsFinishReason                      bool
	maxTokensField                                                      string
	requiresToolResultName, requiresAssistantAfterToolResult            bool
	requiresNonNullAssistantContent, requiresToolsWithToolHistory       bool
	requiresThinkingAsText, requiresReasoningContentOnAssistantMessages bool
	thinkingFormat                                                      string
	chatTemplateKwargs, chatTemplateArgs                                *jsObject
	zaiToolStream, supportsThinkingTokenBudget                          bool
	thinkingTokenBudgetField                                            string
	supportsStrictMode                                                  bool
	supportsMidConvoSystemMessages, supportsMidConvoToolAdditions       bool
	cacheControlFormat                                                  string
	sendSessionAffinityHeaders                                          bool
	sessionAffinityFormat                                               string
	supportsLongCacheRetention                                          bool
	promptCacheKeyMode                                                  string
	vllmPriority                                                        *float64
}

func completionsCompatOf(model *piModel) completionsCompat {
	provider, baseURL := model.Provider, model.BaseURL
	isZai := provider == "zai" || provider == "zai-coding-cn" || strings.Contains(baseURL, "api.z.ai") || strings.Contains(baseURL, "open.bigmodel.cn")
	isTogether := provider == "together" || strings.Contains(baseURL, "api.together.ai") || strings.Contains(baseURL, "api.together.xyz")
	isMoonshot := provider == "moonshotai" || provider == "moonshotai-cn" || strings.Contains(baseURL, "api.moonshot.")
	isOpenRouter := provider == "openrouter" || strings.Contains(baseURL, "openrouter.ai")
	isCFWorkers := provider == "cloudflare-workers-ai" || strings.Contains(baseURL, "api.cloudflare.com")
	isCFGateway := provider == "cloudflare-ai-gateway" || strings.Contains(baseURL, "gateway.ai.cloudflare.com")
	isNvidia := provider == "nvidia" || strings.Contains(baseURL, "integrate.api.nvidia.com")
	isAntLing := provider == "ant-ling" || strings.Contains(baseURL, "api.ant-ling.com")
	isCerebras := provider == "cerebras" || strings.Contains(baseURL, "cerebras.ai")
	isDeepSeek := provider == "deepseek" || strings.Contains(strings.ToLower(baseURL), "deepseek.com")
	isGrok := provider == "xai" || strings.Contains(baseURL, "api.x.ai")
	isNonStandard := isNvidia || isCerebras || isGrok || isTogether || strings.Contains(baseURL, "chutes.ai") ||
		isDeepSeek || isZai || isMoonshot || provider == "opencode" || strings.Contains(baseURL, "opencode.ai") ||
		isCFWorkers || isCFGateway || isAntLing
	useMaxTokens := strings.Contains(baseURL, "chutes.ai") || isDeepSeek || isMoonshot || isCFGateway || isTogether || isNvidia || isAntLing || isZai
	isOpenAI := provider == "openai" || strings.Contains(baseURL, "api.openai.com")
	c := completionsCompat{
		supportsStore:                               !isNonStandard,
		supportsDeveloperRole:                       isOpenAI,
		supportsReasoningEffort:                     !isGrok && !isZai && !isMoonshot && !isTogether && !isCFGateway && !isNvidia && !isAntLing,
		supportsUsageInStreaming:                    true,
		supportsFinishReason:                        true,
		maxTokensField:                              "max_completion_tokens",
		requiresReasoningContentOnAssistantMessages: isDeepSeek,
		thinkingFormat:                              "openai",
		chatTemplateKwargs:                          newJSObject(),
		chatTemplateArgs:                            newJSObject(),
		sendSessionAffinityHeaders:                  isOpenRouter,
		sessionAffinityFormat:                       "openai",
		supportsLongCacheRetention:                  !(isTogether || isCFWorkers || isCFGateway || isNvidia || isAntLing),
	}
	if useMaxTokens {
		c.maxTokensField = "max_tokens"
	}
	switch {
	case isDeepSeek || isAntLing:
		c.thinkingFormat = "deepseek"
	case isZai:
		c.thinkingFormat = "zai"
	case isTogether:
		c.thinkingFormat = "together"
	case isOpenRouter:
		c.thinkingFormat = "openrouter"
	}
	if isOpenRouter {
		c.sessionAffinityFormat = "openrouter"
	}
	if provider == "openrouter" && strings.HasPrefix(model.ID, "anthropic/") {
		c.cacheControlFormat = "anthropic"
	}
	if model.Compat == nil {
		return c
	}
	boolOr := func(field string, fallback bool) bool {
		if b := model.compatBool(field); b != nil {
			return *b
		}
		return fallback
	}
	strOr := func(field, fallback string) string {
		if v, ok := model.compatValue(field); ok {
			if s, ok := v.(string); ok {
				return s
			}
		}
		return fallback
	}
	objOr := func(field string, fallback *jsObject) *jsObject {
		if v, ok := model.compatValue(field); ok {
			if o, ok := v.(*jsObject); ok {
				return o
			}
		}
		return fallback
	}
	c.supportsStore = boolOr("supportsStore", c.supportsStore)
	c.supportsDeveloperRole = boolOr("supportsDeveloperRole", c.supportsDeveloperRole)
	c.supportsReasoningEffort = boolOr("supportsReasoningEffort", c.supportsReasoningEffort)
	c.supportsUsageInStreaming = boolOr("supportsUsageInStreaming", c.supportsUsageInStreaming)
	c.supportsFinishReason = boolOr("supportsFinishReason", c.supportsFinishReason)
	c.maxTokensField = strOr("maxTokensField", c.maxTokensField)
	c.requiresToolResultName = boolOr("requiresToolResultName", false)
	c.requiresAssistantAfterToolResult = boolOr("requiresAssistantAfterToolResult", false)
	c.requiresNonNullAssistantContent = boolOr("requiresNonNullAssistantContent", false)
	c.requiresToolsWithToolHistory = boolOr("requiresToolsWithToolHistory", false)
	c.requiresThinkingAsText = boolOr("requiresThinkingAsText", false)
	c.requiresReasoningContentOnAssistantMessages = boolOr("requiresReasoningContentOnAssistantMessages", c.requiresReasoningContentOnAssistantMessages)
	if format := strOr("thinkingFormat", ""); format == "ant-ling" {
		c.thinkingFormat = "deepseek"
	} else if format != "" {
		c.thinkingFormat = format
	}
	c.chatTemplateKwargs = objOr("chatTemplateKwargs", c.chatTemplateKwargs)
	c.chatTemplateArgs = objOr("chatTemplateArgs", c.chatTemplateArgs)
	c.zaiToolStream = boolOr("zaiToolStream", false)
	c.supportsThinkingTokenBudget = boolOr("supportsThinkingTokenBudget", false)
	c.thinkingTokenBudgetField = strOr("thinkingTokenBudgetField", "")
	c.supportsStrictMode = boolOr("supportsStrictMode", false)
	c.supportsMidConvoSystemMessages = boolOr("supportsMidConvoSystemMessages", false)
	c.supportsMidConvoToolAdditions = boolOr("supportsMidConvoToolAdditions", false)
	c.cacheControlFormat = strOr("cacheControlFormat", c.cacheControlFormat)
	c.sendSessionAffinityHeaders = boolOr("sendSessionAffinityHeaders", c.sendSessionAffinityHeaders)
	c.sessionAffinityFormat = strOr("sessionAffinityFormat", c.sessionAffinityFormat)
	c.supportsLongCacheRetention = boolOr("supportsLongCacheRetention", c.supportsLongCacheRetention)
	c.promptCacheKeyMode = strOr("promptCacheKeyMode", "")
	if v, ok := model.compatValue("vllmPriority"); ok {
		if f, ok := v.(float64); ok {
			c.vllmPriority = &f
		}
	}
	return c
}

// supportsStrictModeDefault is `compat.supportsStrictMode !== false` (the
// detected default is false, so an unset compat sends no strict flag).
func (c completionsCompat) strictFlag(model *piModel) bool {
	if model.Compat != nil {
		if b := model.compatBool("supportsStrictMode"); b != nil {
			return *b
		}
	}
	return c.supportsStrictMode
}

// completionsOptions is the stream() option bag streamSimple builds.
type completionsOptions struct {
	piStreamOptions
	maxTokens       int
	reasoningEffort string
}

// streamOpenAICompletions is openai-completions.js streamSimple.
func streamOpenAICompletions(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
	if options.APIKey == nil || *options.APIKey == "" {
		if !headerPresent(options.Headers, "authorization") && !headerPresent(options.Headers, "cf-aig-authorization") {
			return setupError(model, fmt.Errorf("No API key for provider: %s", model.Provider), options.Signal)
		}
	}
	opts := completionsOptions{piStreamOptions: options, maxTokens: buildBaseMaxTokens(model, messages, options)}
	if options.Reasoning != "" {
		if level := clampThinkingLevel(model, options.Reasoning); level != "off" {
			opts.reasoningEffort = level
		}
	}
	return completionsStream(client, model, messages, opts)
}

func headerPresent(h *headerList, name string) bool {
	v, ok := h.get(name)
	return ok && strings.TrimSpace(v) != ""
}

var completionsReasoningFields = []string{"reasoning_content", "reasoning", "reasoning_text"}

func completionsStream(client *http.Client, model *piModel, context []*piMessage, options completionsOptions) iter.Seq[piEvent] {
	return func(yield func(piEvent) bool) {
		compat := completionsCompatOf(model)
		normalized := resolveTranscript(context, compat.supportsMidConvoSystemMessages)
		output := emptyAssistant(model, "pending")
		stopped := false
		push := func(ev piEvent) {
			if !stopped && !yield(ev) {
				stopped = true
			}
		}
		var streamedDetails []*jsObject
		streamedField := ""
		streamedOpaque := ""
		applyReplay := func(block *piContent) {
			if streamedDetails != nil {
				arr := make([]any, len(streamedDetails))
				for i, d := range streamedDetails {
					arr[i] = d
				}
				block.ThinkingSignature = strPtr(jsStringify(arr))
			} else if streamedOpaque != "" {
				o := newJSObject()
				if streamedField != "" {
					o.set("field", streamedField)
				}
				o.set("reasoning_opaque", streamedOpaque)
				block.ThinkingSignature = strPtr(jsStringify(o))
			}
		}
		fail := func(err error) {
			for i := range output.Content {
				if output.Content[i].Type == piThinking {
					applyReplay(&output.Content[i])
				}
			}
			output.StopReason = "error"
			if aborted(options.Signal) {
				output.StopReason = "aborted"
			}
			message := formatProviderError(err, "")
			if pe, ok := err.(*providerError); ok && pe.cause != nil {
				if raw, ok := pe.cause.(*rawMetadata); ok && !strings.Contains(message, raw.text) {
					message += "\n" + raw.text
				}
			}
			output.ErrorMessage = &message
			push(piEvent{Type: "error", Message: output})
		}
		apiKey := "unused"
		if options.APIKey != nil && *options.APIKey != "" {
			apiKey = *options.APIKey
		}
		retention := resolveCacheRetention(options.CacheRetention)
		sessionID := options.SessionID
		if retention == "none" {
			sessionID = ""
		}
		headers := newHeaderList().set("User-Agent", userAgent()).mergeMap(model.Headers)
		if model.Provider == "github-copilot" {
			headers.merge(buildCopilotDynamicHeaders(normalized))
		}
		if sessionID != "" && compat.sendSessionAffinityHeaders {
			if compat.sessionAffinityFormat == "openrouter" {
				headers.set("x-session-id", sessionID)
			} else {
				if compat.sessionAffinityFormat == "openai" {
					headers.set("session_id", sessionID)
				}
				headers.set("x-client-request-id", sessionID).set("x-session-affinity", sessionID)
			}
		}
		headers.merge(options.Headers)
		request := newHeaderList().set("Authorization", "Bearer "+apiKey).set("Content-Type", "application/json").set("Accept", "application/json")
		request.merge(headers)
		params := completionsParams(model, normalized, options, compat, retention)
		response, err := postStream(client, options.Signal, options.TimeoutMs, strings.TrimRight(model.BaseURL, "/")+"/chat/completions", request, params)
		if err != nil {
			fail(openAISDKError(err, options.Signal))
			return
		}
		defer response.Body.Close()
		push(piEvent{Type: "start"})
		var textBlock, thinkingBlock = -1, -1
		hasFinishReason := false
		toolByIndex := map[int]int{}
		toolByID := map[string]int{}
		toolStreamIndex := map[int]*int{}
		finishBlock := func(index int) {
			block := &output.Content[index]
			switch block.Type {
			case piText:
				push(piEvent{Type: "text_end", ContentIndex: index, Content: block.Text})
			case piThinking:
				applyReplay(block)
				push(piEvent{Type: "thinking_end", ContentIndex: index, Content: block.Thinking})
			case piToolCall:
				args, argsErr := parseToolCallArguments(block.partialJSON)
				block.Arguments, block.ArgumentsError, block.partialJSON = args, argsErr, ""
				call := *block
				push(piEvent{Type: "toolcall_end", ContentIndex: index, ToolCall: &call})
			}
		}
		ensureText := func() int {
			if textBlock < 0 {
				output.Content = append(output.Content, piContent{Type: piText})
				textBlock = len(output.Content) - 1
				push(piEvent{Type: "text_start", ContentIndex: textBlock})
			}
			return textBlock
		}
		ensureThinking := func(signature string) int {
			if thinkingBlock < 0 {
				output.Content = append(output.Content, piContent{Type: piThinking, ThinkingSignature: strPtr(signature)})
				thinkingBlock = len(output.Content) - 1
				push(piEvent{Type: "thinking_start", ContentIndex: thinkingBlock})
			}
			return thinkingBlock
		}
		ensureTool := func(call any) int {
			var streamIndex *int
			if f, ok := numField(call, "index"); ok {
				i := int(f)
				streamIndex = &i
			}
			name, _ := strField(objField(call, "function"), "name")
			id, _ := strField(call, "id")
			index := -1
			if streamIndex != nil {
				if i, ok := toolByIndex[*streamIndex]; ok {
					index = i
				}
			}
			if index < 0 && id != "" {
				if i, ok := toolByID[id]; ok {
					index = i
				}
			}
			if index < 0 {
				output.Content = append(output.Content, piContent{Type: piToolCall, ID: id, Name: name, Arguments: newJSObject()})
				index = len(output.Content) - 1
				toolStreamIndex[index] = streamIndex
				if streamIndex != nil {
					toolByIndex[*streamIndex] = index
				}
				if id != "" {
					toolByID[id] = index
				}
				push(piEvent{Type: "toolcall_start", ContentIndex: index, ToolID: id, ToolName: name})
			}
			if streamIndex != nil && toolStreamIndex[index] == nil {
				toolStreamIndex[index] = streamIndex
				toolByIndex[*streamIndex] = index
			}
			if id != "" {
				toolByID[id] = index
			}
			if output.Content[index].Name == "" && name != "" {
				output.Content[index].Name = name
			}
			return index
		}
		var streamErr error
		readErr := readSSE(response.Body, func(ev sseEvent) bool {
			if stopped {
				return false
			}
			if strings.HasPrefix(ev.data, "[DONE]") {
				return true
			}
			chunk, err := jsonParse(ev.data)
			if err != nil {
				streamErr = err
				return false
			}
			if errValue, ok := anyField(chunk, "error"); ok && jsTruthy(errValue) {
				streamErr = openAIAPIError(nil, errValue, "")
				return false
			}
			if _, ok := chunk.(*jsObject); !ok {
				return true
			}
			if output.ResponseID == nil {
				if id, ok := strField(chunk, "id"); ok && id != "" {
					output.ResponseID = strPtr(id)
				}
			}
			if m, ok := strField(chunk, "model"); ok && m != "" && m != model.ID && output.ResponseModel == nil {
				output.ResponseModel = strPtr(m)
			}
			usage := objField(chunk, "usage")
			if usage != nil {
				output.Usage = parseCompletionsUsage(usage)
			}
			choices, _ := arrField(chunk, "choices")
			if len(choices) == 0 {
				return true
			}
			choice := choices[0]
			if _, ok := choice.(*jsObject); !ok {
				return true
			}
			if usage == nil {
				if u := objField(choice, "usage"); u != nil {
					output.Usage = parseCompletionsUsage(u)
				}
			}
			if reason, ok := anyField(choice, "finish_reason"); ok && jsTruthy(reason) {
				stop, message := completionsStopReason(reason)
				output.StopReason = stop
				if message != "" {
					output.ErrorMessage = strPtr(message)
				}
				hasFinishReason = true
			}
			delta := objField(choice, "delta")
			if delta == nil {
				return true
			}
			for _, field := range completionsReasoningFields {
				if text, ok := strField(delta, field); ok && text != "" {
					signature := field
					if model.Provider == "opencode-go" && field == "reasoning" {
						signature = "reasoning_content"
					}
					streamedField = signature
					i := ensureThinking(signature)
					output.Content[i].Thinking += text
					push(piEvent{Type: "thinking_delta", ContentIndex: i, Delta: text})
					break
				}
			}
			if opaque, ok := strField(delta, "reasoning_opaque"); ok && opaque != "" {
				ensureThinking("")
				streamedOpaque = opaque
			}
			if details, ok := arrField(delta, "reasoning_details"); ok {
				for _, detail := range details {
					d, ok := detail.(*jsObject)
					if !ok || !isReasoningDetail(d) {
						continue
					}
					ensureThinking("")
					if streamedDetails == nil {
						streamedDetails = []*jsObject{}
					}
					streamedDetails = appendReasoningDetail(streamedDetails, d)
				}
			}
			if text, ok := strField(delta, "content"); ok && text != "" {
				i := ensureText()
				output.Content[i].Text += text
				push(piEvent{Type: "text_delta", ContentIndex: i, Delta: text})
			}
			if calls, ok := arrField(delta, "tool_calls"); ok {
				for _, call := range calls {
					i := ensureTool(call)
					block := &output.Content[i]
					if id, ok := strField(call, "id"); ok && id != "" && block.ID == "" {
						block.ID = id
						toolByID[id] = i
					}
					fn := objField(call, "function")
					if name, ok := strField(fn, "name"); ok && name != "" && block.Name == "" {
						block.Name = name
					}
					text := ""
					if args, ok := strField(fn, "arguments"); ok && args != "" {
						text = args
						block.partialJSON += args
					}
					push(piEvent{Type: "toolcall_delta", ContentIndex: i, Delta: text})
				}
			}
			return !stopped
		})
		if stopped {
			return
		}
		if streamErr == nil && readErr != nil {
			streamErr = streamReadError(readErr, options.Signal)
		}
		if streamErr != nil {
			fail(streamErr)
			return
		}
		for i := range output.Content {
			finishBlock(i)
		}
		if aborted(options.Signal) || output.StopReason == "aborted" {
			fail(&piError{message: "Request was aborted"})
			return
		}
		if !hasFinishReason && !compat.supportsFinishReason {
			output.StopReason = "stop"
			for _, block := range output.Content {
				if block.Type == piToolCall {
					output.StopReason = "toolUse"
				}
			}
		}
		if output.StopReason == "error" {
			message := "Provider returned an error stop reason"
			if output.ErrorMessage != nil && *output.ErrorMessage != "" {
				message = *output.ErrorMessage
			}
			fail(&piError{message: message})
			return
		}
		if (compat.supportsFinishReason && !hasFinishReason) || output.StopReason == "pending" {
			fail(&piError{message: "Stream ended without finish_reason"})
			return
		}
		push(piEvent{Type: "done", Message: output})
	}
}

// streamReadError maps a body read failure (undici's "terminated").
func streamReadError(err error, signal context.Context) error {
	if aborted(signal) {
		return &connectionError{message: "Request was aborted.", cause: err}
	}
	return &piError{message: "terminated", cause: err}
}

// rawMetadata carries OpenRouter's `error.metadata.raw` detail.
type rawMetadata struct{ text string }

func (r *rawMetadata) Error() string { return r.text }

// openAIAPIError is the OpenAI SDK APIError for (status, error, message).
func openAIAPIError(status *int, errValue any, message string) *providerError {
	msg := message
	if m, ok := anyField(errValue, "message"); ok && jsTruthy(m) {
		if s, ok := m.(string); ok {
			msg = s
		} else {
			msg = jsStringify(m)
		}
	} else if errValue != nil && !isUndefined(errValue) {
		msg = jsStringify(errValue)
	}
	text := msg
	switch {
	case status != nil && msg != "":
		text = fmt.Sprintf("%d %s", *status, msg)
	case status != nil:
		text = fmt.Sprintf("%d status code (no body)", *status)
	case msg == "":
		text = "(no status code or body)"
	}
	pe := &providerError{status: status, message: text}
	if obj, ok := errValue.(*jsObject); ok && obj.len() > 0 {
		pe.body, pe.hasBody = jsStringify(obj), true
		if raw, ok := anyField(objField(obj, "metadata"), "raw"); ok && jsTruthy(raw) {
			s, isString := raw.(string)
			if !isString {
				s = jsStringify(raw)
			}
			pe.cause = &rawMetadata{text: s}
		}
	}
	return pe
}

// openAISDKError maps a postStream failure the way the OpenAI SDK reports it.
func openAISDKError(err error, signal context.Context) error {
	if failure, ok := err.(*httpFailure); ok {
		status := failure.status
		parsed, parseErr := jsonParse(failure.body)
		if parseErr != nil || failure.body == "" {
			return openAIAPIError(&status, undefinedValue{}, failure.body)
		}
		return openAIAPIError(&status, fieldOrUndefined(parsed, "error"), "")
	}
	return err
}

// parseCompletionsUsage is openai-completions.js parseChunkUsage (cost
// omitted).
func parseCompletionsUsage(raw *jsObject) piUsage {
	prompt := int(numOr(raw, "prompt_tokens"))
	details := objField(raw, "prompt_tokens_details")
	cacheRead := int(nullishNum(fieldOrUndefined(details, "cached_tokens"), fieldOrUndefined(raw, "prompt_cache_hit_tokens"), fieldOrUndefined(raw, "cached_tokens")))
	cacheWrite := int(numOr(details, "cache_write_tokens"))
	input := max(0, prompt-cacheRead-cacheWrite)
	output := int(numOr(raw, "completion_tokens"))
	return piUsage{Input: input, Output: output, CacheRead: cacheRead, CacheWrite: cacheWrite, TotalTokens: input + output + cacheRead + cacheWrite}
}

// completionsStopReason is openai-completions.js mapStopReason.
func completionsStopReason(reason any) (string, string) {
	s, _ := reason.(string)
	switch s {
	case "stop", "end":
		return "stop", ""
	case "length":
		return "length", ""
	case "function_call", "tool_calls":
		return "toolUse", ""
	}
	if _, ok := reason.(string); !ok {
		s = jsStringify(reason)
	}
	return "error", "Provider finish_reason: " + s
}

func isReasoningDetail(d *jsObject) bool {
	if id, ok := d.get("id"); ok && id != nil {
		if _, ok := id.(string); !ok {
			return false
		}
	}
	if format, ok := d.get("format"); ok {
		if _, ok := format.(string); !ok {
			return false
		}
	}
	if index, ok := d.get("index"); ok {
		if _, ok := index.(float64); !ok {
			return false
		}
	}
	kind, _ := strField(d, "type")
	switch kind {
	case "reasoning.summary":
		_, ok := strField(d, "summary")
		return ok
	case "reasoning.encrypted":
		_, ok := strField(d, "data")
		return ok
	case "reasoning.text":
		if _, ok := strField(d, "text"); !ok {
			return false
		}
		sig, present := d.get("signature")
		_, isString := sig.(string)
		return !present || sig == nil || isString
	}
	return false
}

func appendReasoningDetail(details []*jsObject, detail *jsObject) []*jsObject {
	kind, _ := strField(detail, "type")
	if len(details) > 0 {
		last := details[len(details)-1]
		lastKind, _ := strField(last, "type")
		fill := func() {
			if v, ok := last.get("id"); !ok || v == nil {
				if id, ok := detail.get("id"); ok {
					last.set("id", id)
				}
			}
			if v, _ := last.get("format"); !jsTruthy(v) {
				if f, ok := detail.get("format"); ok {
					last.set("format", f)
				}
			}
			if v, ok := last.get("index"); !ok || v == nil {
				if i, ok := detail.get("index"); ok {
					last.set("index", i)
				}
			}
		}
		if kind == "reasoning.text" && lastKind == "reasoning.text" {
			a, _ := strField(last, "text")
			b, _ := strField(detail, "text")
			last.set("text", a+b)
			if v, _ := last.get("signature"); !jsTruthy(v) {
				if s, ok := detail.get("signature"); ok {
					last.set("signature", s)
				}
			}
			fill()
			return details
		}
		if kind == "reasoning.summary" && lastKind == "reasoning.summary" {
			a, _ := strField(last, "summary")
			b, _ := strField(detail, "summary")
			last.set("summary", a+b)
			fill()
			return details
		}
	}
	return append(details, jsClone(detail).(*jsObject))
}

// reasoningReplay is decodeThinkingSignature's union.
type reasoningReplay struct {
	kind    string // field, details, opaque
	field   string
	details []any
	opaque  string
}

func decodeThinkingSignature(signature *string) *reasoningReplay {
	if signature == nil || *signature == "" {
		return nil
	}
	s := *signature
	for _, field := range completionsReasoningFields {
		if s == field {
			return &reasoningReplay{kind: "field", field: s}
		}
	}
	switch s[0] {
	case '[':
		parsed, err := jsonParse(s)
		arr, ok := parsed.([]any)
		if err != nil || !ok || len(arr) == 0 {
			return nil
		}
		for _, d := range arr {
			obj, ok := d.(*jsObject)
			if !ok || !isReasoningDetail(obj) {
				return nil
			}
		}
		return &reasoningReplay{kind: "details", details: arr}
	case '{':
		parsed, err := jsonParse(s)
		obj, ok := parsed.(*jsObject)
		if err != nil || !ok {
			return nil
		}
		opaque, ok := strField(obj, "reasoning_opaque")
		if !ok || opaque == "" {
			return nil
		}
		field, present := obj.get("field")
		if !present {
			return &reasoningReplay{kind: "opaque", opaque: opaque}
		}
		if f, ok := field.(string); ok {
			for _, known := range completionsReasoningFields {
				if f == known {
					return &reasoningReplay{kind: "opaque", field: f, opaque: opaque}
				}
			}
		}
	}
	return nil
}

func resolveReasoningReplay(thinking []piContent, calls []piContent) *reasoningReplay {
	signatures := make([]*reasoningReplay, len(thinking))
	for i, block := range thinking {
		signatures[i] = decodeThinkingSignature(block.ThinkingSignature)
	}
	for _, s := range signatures {
		if s != nil && s.kind == "details" {
			return s
		}
	}
	var legacy []any
	for _, call := range calls {
		if call.ThoughtSignature == nil || !strings.HasPrefix(*call.ThoughtSignature, "{") {
			continue
		}
		parsed, err := jsonParse(*call.ThoughtSignature)
		obj, ok := parsed.(*jsObject)
		if err != nil || !ok || !isReasoningDetail(obj) {
			continue
		}
		kind, _ := strField(obj, "type")
		id, _ := strField(obj, "id")
		data, _ := strField(obj, "data")
		if kind == "reasoning.encrypted" && id != "" && data != "" {
			legacy = append(legacy, obj)
		}
	}
	if len(legacy) > 0 {
		return &reasoningReplay{kind: "details", details: legacy}
	}
	for i := len(signatures) - 1; i >= 0; i-- {
		if signatures[i] != nil && signatures[i].kind == "opaque" {
			return signatures[i]
		}
	}
	for i, block := range thinking {
		if strings.TrimSpace(block.Thinking) != "" {
			if signatures[i] != nil && signatures[i].kind == "field" {
				return signatures[i]
			}
			return nil
		}
	}
	return nil
}

var nonIDChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// completionsParams is openai-completions.js buildParams.
func completionsParams(model *piModel, context []*piMessage, options completionsOptions, compat completionsCompat, retention string) *jsObject {
	support := "none"
	if compat.supportsMidConvoSystemMessages && compat.supportsMidConvoToolAdditions {
		support = "additions"
	}
	tools := resolveTranscriptTools(context, support)
	messages := completionsMessages(model, context, compat)
	var cacheControl *jsObject
	if compat.cacheControlFormat == "anthropic" && retention != "none" {
		cacheControl = newJSObject().set("type", "ephemeral")
		if retention == "long" && compat.supportsLongCacheRetention {
			cacheControl.set("ttl", "1h")
		}
	}
	mode := compat.promptCacheKeyMode
	if mode == "" {
		mode = "auto"
	}
	supportsKey := mode == "enabled" || (mode == "auto" && (strings.Contains(model.BaseURL, "api.openai.com") || (retention == "long" && compat.supportsLongCacheRetention)))
	params := newJSObject().set("model", model.ID).set("messages", messages).set("stream", true)
	if retention != "none" && supportsKey && options.SessionID != "" {
		params.set("prompt_cache_key", clampRunes(options.SessionID, 64))
	}
	if retention == "long" && compat.supportsLongCacheRetention {
		params.set("prompt_cache_retention", "24h")
	}
	if compat.supportsUsageInStreaming {
		params.set("stream_options", newJSObject().set("include_usage", true))
	}
	if compat.supportsStore {
		params.set("store", false)
	}
	if options.maxTokens != 0 {
		if compat.maxTokensField == "max_tokens" {
			params.set("max_tokens", float64(options.maxTokens))
		} else {
			params.set("max_completion_tokens", float64(options.maxTokens))
		}
	}
	if options.Temperature != nil {
		params.set("temperature", *options.Temperature)
	}
	var toolList []any
	if len(tools.requestTools) > 0 {
		toolList = completionsTools(tools.requestTools, compat, model)
		params.set("tools", toolList)
		if compat.zaiToolStream {
			params.set("tool_stream", true)
		}
	} else if compat.requiresToolsWithToolHistory && hasToolHistory(context) {
		toolList = []any{}
		params.set("tools", toolList)
	}
	if cacheControl != nil {
		applyCompletionsCacheControl(messages, toolList, cacheControl)
	}
	if compat.vllmPriority != nil {
		params.set("priority", *compat.vllmPriority)
	}
	effort := options.reasoningEffort
	level := func(name string) (string, bool, bool) {
		if model.ThinkingLevelMap == nil {
			return "", false, false
		}
		v, present := model.ThinkingLevelMap[name]
		if !present {
			return "", false, false
		}
		if v == nil {
			return "", true, true
		}
		return *v, true, false
	}
	mappedOr := func(name, fallback string) string {
		if v, present, isNull := level(name); present && !isNull {
			return v
		}
		return fallback
	}
	offIsNull := func() bool { _, present, isNull := level("off"); return present && isNull }
	var budget *float64
	if effort != "" && model.Reasoning {
		ceiling := float64(model.MaxTokens)
		if v, ok := params.get("max_tokens"); ok {
			ceiling = v.(float64)
		} else if v, ok := params.get("max_completion_tokens"); ok {
			ceiling = v.(float64)
		}
		b := clampThinkingBudgetToAnswerRoom(thinkingBudgetForLevel(effort, options.ThinkingBudgets), ceiling)
		if b > 0 {
			budget = &b
		}
	}
	switch {
	case compat.thinkingFormat == "zai" && model.Reasoning:
		if effort != "" {
			params.set("thinking", newJSObject().set("type", "enabled").set("clear_thinking", false))
		} else {
			params.set("thinking", newJSObject().set("type", "disabled"))
		}
		if effort != "" && compat.supportsReasoningEffort {
			v, present, isNull := level(effort)
			if !present {
				params.set("reasoning_effort", effort)
			} else if !isNull {
				params.set("reasoning_effort", v)
			}
		}
	case compat.thinkingFormat == "qwen" && model.Reasoning:
		params.set("enable_thinking", effort != "")
		if effort != "" && compat.supportsReasoningEffort {
			params.set("reasoning_effort", mappedOr(effort, effort))
		}
	case compat.thinkingFormat == "qwen-chat-template" && model.Reasoning:
		params.set("chat_template_kwargs", newJSObject().set("enable_thinking", effort != "").set("preserve_thinking", true))
	case compat.thinkingFormat == "chat-template" && model.Reasoning:
		if values := chatTemplateValues(model, effort, compat.chatTemplateKwargs, budget); values != nil {
			params.set("chat_template_kwargs", values)
		}
	case compat.thinkingFormat == "baseten" && model.Reasoning:
		if values := chatTemplateValues(model, effort, compat.chatTemplateArgs, budget); values != nil {
			params.set("chat_template_args", values)
		}
		if compat.supportsReasoningEffort {
			name := "off"
			if effort != "" {
				name = effort
			}
			v, present, isNull := level(name)
			switch {
			case !present && effort != "":
				params.set("reasoning_effort", effort)
			case present && !isNull:
				params.set("reasoning_effort", v)
			}
		}
	case compat.thinkingFormat == "deepseek" && model.Reasoning:
		if effort != "" {
			params.set("thinking", newJSObject().set("type", "enabled"))
		} else if !offIsNull() {
			params.set("thinking", newJSObject().set("type", "disabled"))
		}
		if effort != "" && compat.supportsReasoningEffort {
			params.set("reasoning_effort", mappedOr(effort, effort))
		}
	case compat.thinkingFormat == "openrouter" && model.Reasoning:
		if effort != "" {
			params.set("reasoning", newJSObject().set("effort", mappedOr(effort, effort)))
		} else if !offIsNull() {
			params.set("reasoning", newJSObject().set("effort", mappedOr("off", "none")))
		}
	case compat.thinkingFormat == "together" && model.Reasoning:
		params.set("reasoning", newJSObject().set("enabled", effort != ""))
		if effort != "" && compat.supportsReasoningEffort {
			params.set("reasoning_effort", mappedOr(effort, effort))
		}
	case compat.thinkingFormat == "string-thinking" && model.Reasoning:
		if effort != "" {
			params.set("thinking", mappedOr(effort, effort))
		} else if !offIsNull() {
			params.set("thinking", mappedOr("off", "none"))
		}
	case effort != "" && model.Reasoning && compat.supportsReasoningEffort:
		params.set("reasoning_effort", mappedOr(effort, effort))
	case effort == "" && model.Reasoning && compat.supportsReasoningEffort:
		if v, present, isNull := level("off"); present && !isNull {
			params.set("reasoning_effort", v)
		}
	}
	field := compat.thinkingTokenBudgetField
	if field == "" && compat.supportsThinkingTokenBudget {
		field = "thinking_token_budget"
	}
	if field != "" && budget != nil {
		params.set(field, *budget)
	}
	return params
}

func clampRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

func hasToolHistory(messages []*piMessage) bool {
	for _, m := range messages {
		if m.Role == roleToolResult {
			return true
		}
		if m.Role == roleAssistant {
			for _, b := range m.Content {
				if b.Type == piToolCall {
					return true
				}
			}
		}
	}
	return false
}

func chatTemplateValues(model *piModel, effort string, values *jsObject, budget *float64) *jsObject {
	out := newJSObject()
	for _, key := range values.ordered() {
		value := values.values[key]
		obj, isObj := value.(*jsObject)
		if !isObj {
			out.set(key, value)
			continue
		}
		if effort == "" {
			if omit, _ := obj.get("omitWhenOff"); jsTruthy(omit) {
				continue
			}
		}
		variable, _ := strField(obj, "$var")
		switch variable {
		case "thinking.enabled":
			out.set(key, effort != "")
			continue
		case "thinking.budget":
			if budget != nil {
				out.set(key, *budget)
			}
			continue
		}
		name := "off"
		if effort != "" {
			name = effort
		}
		mapped, present := model.ThinkingLevelMap[name]
		switch {
		case !present || model.ThinkingLevelMap == nil:
			if effort != "" {
				out.set(key, effort)
			}
		case mapped != nil:
			out.set(key, *mapped)
		}
	}
	if out.len() == 0 {
		return nil
	}
	return out
}

func applyCompletionsCacheControl(messages []any, tools []any, cacheControl *jsObject) {
	for _, m := range messages {
		role, _ := strField(m, "role")
		if role == "system" || role == "developer" {
			addCacheControlToText(m.(*jsObject), cacheControl)
			break
		}
	}
	if len(tools) > 0 {
		tools[len(tools)-1].(*jsObject).set("cache_control", cacheControl)
	}
	for i := len(messages) - 1; i >= 0; i-- {
		role, _ := strField(messages[i], "role")
		if role == "user" || role == "assistant" || role == "tool" {
			if addCacheControlToText(messages[i].(*jsObject), cacheControl) {
				return
			}
		}
	}
}

func addCacheControlToText(message *jsObject, cacheControl *jsObject) bool {
	content, _ := message.get("content")
	switch c := content.(type) {
	case string:
		if c == "" {
			return false
		}
		message.set("content", []any{newJSObject().set("type", "text").set("text", c).set("cache_control", cacheControl)})
		return true
	case []any:
		for i := len(c) - 1; i >= 0; i-- {
			if kind, _ := strField(c[i], "type"); kind == "text" {
				c[i].(*jsObject).set("cache_control", cacheControl)
				return true
			}
		}
	}
	return false
}

func completionsTools(tools []piTool, compat completionsCompat, model *piModel) []any {
	out := make([]any, len(tools))
	strict := compat.strictFlag(model)
	for i, tool := range tools {
		params, err := jsParse(tool.Parameters)
		if err != nil {
			params = undefinedValue{}
		}
		fn := newJSObject().set("name", tool.Name).set("description", tool.Description).set("parameters", params)
		if strict {
			fn.set("strict", false)
		}
		out[i] = newJSObject().set("type", "function").set("function", fn)
	}
	return out
}

// renderSystemMessageUpdate / getSystemMessageText for section-less system
// messages are both the content text.
func systemMessageText(m *piMessage) string { return m.SystemText }

// completionsMessages is openai-completions.js convertMessages.
func completionsMessages(model *piModel, context []*piMessage, compat completionsCompat) []any {
	normalized := resolveTranscript(context, compat.supportsMidConvoSystemMessages)
	normalize := func(id string, _ *piModel, _ *piMessage) string {
		if i := strings.Index(id, "|"); i >= 0 {
			callID := nonIDChars.ReplaceAllString(id[:i], "_")
			itemID := nonIDChars.ReplaceAllString(id[i+1:], "_")
			combined := callID
			if itemID != "" {
				combined = callID + "_" + itemID
			}
			if jsLen(combined) <= 40 {
				return combined
			}
			hash := shortHash(id)
			if len(hash) > 8 {
				hash = hash[:8]
			}
			return jsSlice(callID, max(1, 40-len(hash)-1)) + "_" + hash
		}
		if model.Provider == "openai" && jsLen(id) > 40 {
			return jsSlice(id, 40)
		}
		return id
	}
	transformed := transformMessages(normalized, model, normalize)
	support := "none"
	if compat.supportsMidConvoSystemMessages && compat.supportsMidConvoToolAdditions {
		support = "additions"
	}
	tools := resolveTranscriptTools(normalized, support)
	instructionRole := "system"
	if model.Reasoning && compat.supportsDeveloperRole {
		instructionRole = "developer"
	}
	var params []any
	lastRole := ""
	systemIndex := 0
	for i := 0; i < len(transformed); i++ {
		msg := transformed[i]
		if compat.requiresAssistantAfterToolResult && lastRole == roleToolResult && msg.Role == roleUser {
			params = append(params, newJSObject().set("role", "assistant").set("content", "I have processed the tool results."))
		}
		switch msg.Role {
		case roleSystem:
			var added []piTool
			if systemIndex >= tools.folded {
				added = msg.ToolsAdded
			}
			systemIndex++
			if len(added) > 0 {
				params = append(params, newJSObject().set("role", "system").set("tools", completionsTools(added, compat, model)))
			}
			if text := systemMessageText(msg); text != "" {
				params = append(params, newJSObject().set("role", instructionRole).set("content", text))
			}
		case roleUser:
			if msg.UserText != nil {
				params = append(params, newJSObject().set("role", "user").set("content", *msg.UserText))
				break
			}
			var content []any
			for _, item := range msg.Content {
				if item.Type == piText {
					if item.Text == "" {
						continue
					}
					content = append(content, newJSObject().set("type", "text").set("text", item.Text))
				} else if item.Type == piImage {
					content = append(content, newJSObject().set("type", "image_url").set("image_url", newJSObject().set("url", "data:"+item.MimeType+";base64,"+item.Data)))
				}
			}
			if len(content) == 0 {
				continue
			}
			params = append(params, newJSObject().set("role", "user").set("content", content))
		case roleAssistant:
			assistant := newJSObject().set("role", "assistant")
			if compat.requiresAssistantAfterToolResult || compat.requiresNonNullAssistantContent {
				assistant.set("content", "")
			} else {
				assistant.set("content", nil)
			}
			var textParts []any
			var textJoined strings.Builder
			var thinking, calls, nonEmptyThinking []piContent
			for _, block := range msg.Content {
				switch block.Type {
				case piText:
					if strings.TrimSpace(block.Text) != "" {
						textParts = append(textParts, newJSObject().set("type", "text").set("text", block.Text))
						textJoined.WriteString(block.Text)
					}
				case piThinking:
					thinking = append(thinking, block)
					if strings.TrimSpace(block.Thinking) != "" {
						nonEmptyThinking = append(nonEmptyThinking, block)
					}
				case piToolCall:
					calls = append(calls, block)
				}
			}
			replay := resolveReasoningReplay(thinking, calls)
			if len(nonEmptyThinking) > 0 {
				if compat.requiresThinkingAsText {
					parts := make([]string, len(nonEmptyThinking))
					for i, b := range nonEmptyThinking {
						parts[i] = b.Thinking
					}
					assistant.set("content", append([]any{newJSObject().set("type", "text").set("text", strings.Join(parts, "\n\n"))}, textParts...))
				} else {
					if textJoined.Len() > 0 {
						assistant.set("content", textJoined.String())
					}
					if replay == nil || replay.kind != "details" {
						field := ""
						if replay != nil {
							field = replay.field
						}
						if model.Provider == "opencode-go" && field == "reasoning" {
							field = "reasoning_content"
						}
						if field != "" {
							parts := make([]string, len(nonEmptyThinking))
							for i, b := range nonEmptyThinking {
								parts[i] = b.Thinking
							}
							assistant.set(field, strings.Join(parts, "\n"))
						}
					}
				}
			} else if textJoined.Len() > 0 {
				assistant.set("content", textJoined.String())
			}
			if len(calls) > 0 {
				list := make([]any, len(calls))
				for i, call := range calls {
					args := call.Arguments
					if args == nil {
						args = newJSObject()
					}
					list[i] = newJSObject().set("id", call.ID).set("type", "function").
						set("function", newJSObject().set("name", call.Name).set("arguments", jsStringify(args)))
				}
				assistant.set("tool_calls", list)
			}
			if replay != nil && replay.kind == "details" {
				assistant.set("reasoning_details", replay.details)
			} else if replay != nil && replay.kind == "opaque" {
				assistant.set("reasoning_opaque", replay.opaque)
			}
			if compat.requiresReasoningContentOnAssistantMessages && model.Reasoning {
				if _, ok := assistant.get("reasoning_content"); !ok {
					assistant.set("reasoning_content", "")
				}
			}
			content, _ := assistant.get("content")
			hasContent := false
			switch c := content.(type) {
			case string:
				hasContent = c != ""
			case []any:
				hasContent = len(c) > 0
			}
			if _, hasCalls := assistant.get("tool_calls"); !hasContent && !hasCalls {
				continue
			}
			params = append(params, assistant)
		case roleToolResult:
			var images []any
			j := i
			for ; j < len(transformed) && transformed[j].Role == roleToolResult; j++ {
				tool := transformed[j]
				text := contentText(tool.Content, "\n")
				hasImages := false
				for _, c := range tool.Content {
					if c.Type == piImage {
						hasImages = true
					}
				}
				result := text
				if strings.TrimSpace(text) == "" {
					result = "(no tool output)"
					if hasImages {
						result = "(see attached image)"
					}
				}
				entry := newJSObject().set("role", "tool").set("content", result).set("tool_call_id", tool.ToolCallID)
				if compat.requiresToolResultName && tool.ToolName != "" {
					entry.set("name", tool.ToolName)
				}
				params = append(params, entry)
				if hasImages && model.hasInput("image") {
					for _, c := range tool.Content {
						if c.Type == piImage {
							images = append(images, newJSObject().set("type", "image_url").set("image_url", newJSObject().set("url", "data:"+c.MimeType+";base64,"+c.Data)))
						}
					}
				}
			}
			i = j - 1
			if len(images) > 0 {
				if compat.requiresAssistantAfterToolResult {
					params = append(params, newJSObject().set("role", "assistant").set("content", "I have processed the tool results."))
				}
				params = append(params, newJSObject().set("role", "user").set("content",
					append([]any{newJSObject().set("type", "text").set("text", "Attached image(s) from tool result:")}, images...)))
				lastRole = roleUser
			} else {
				lastRole = roleToolResult
			}
			continue
		}
		lastRole = msg.Role
	}
	if params == nil {
		params = []any{}
	}
	return params
}

// shortHash is utils/hash.js shortHash.
func shortHash(s string) string {
	var h1, h2 uint32 = 0xdeadbeef, 0x41c6ce57
	for _, unit := range utf16Units(s) {
		ch := uint32(unit)
		h1 = (h1 ^ ch) * 2654435761
		h2 = (h2 ^ ch) * 1597334677
	}
	h1 = ((h1 ^ (h1 >> 16)) * 2246822507) ^ ((h2 ^ (h2 >> 13)) * 3266489909)
	h2 = ((h2 ^ (h2 >> 16)) * 2246822507) ^ ((h1 ^ (h1 >> 13)) * 3266489909)
	return formatBase36(h2) + formatBase36(h1)
}
