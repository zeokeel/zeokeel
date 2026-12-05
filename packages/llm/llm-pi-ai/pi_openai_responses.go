// Go-only port of pi-ai 1.7.0 api/openai-responses.js and
// api/openai-responses-shared.js (DSH reaches them through
// @earendil-works/pi-ai; no DSH file). Grammar ("custom") tools, service
// tiers, GitHub Copilot headers, sampling params and cost are not ported.

package llmpiai

import (
	"errors"
	"fmt"
	"iter"
	"net/http"
	"regexp"
	"strings"
)

var openAIToolCallProviders = map[string]bool{"openai": true, "openai-codex": true, "opencode": true}

const (
	openAIResponsesMinOutputTokens  = 16
	chatGPTUsageURL                 = "https://chatgpt.com/settings/usage"
	chatGPTWorkspaceLimitHint       = "You've reached your ChatGPT workspace's usage limit. Ask your workspace admin to increase it at admin.openai.com → Workspace → Usage limits."
	configurationUpdateRequestLevel = "medium"
)

type responsesCompat struct {
	supportsDeveloperRole           bool
	supportsMidConvoSystemMessages  bool
	sessionAffinityFormat           string
	promptCacheKeyMode              string
	supportsLongCacheRetention      bool
	supportsStrictMode              bool
	supportsAdditionalTools         bool
	supportsToolSearch              bool
	supportsExplicitPromptCacheMode bool
	supportsMaxOutputTokens         bool
	supportsMidConvoEffort          bool
	// explicitStrictNull sends `"strict": null` on every tool (Codex).
	explicitStrictNull bool
}

func responsesCompatOf(model *piModel) responsesCompat {
	flag := func(name string, def bool) bool {
		if b := model.compatBool(name); b != nil {
			return *b
		}
		return def
	}
	str := func(name, def string) string {
		if s := model.compatString(name); s != "" {
			return s
		}
		return def
	}
	affinity := "openai"
	if model.Provider == "openrouter" || strings.Contains(model.BaseURL, "openrouter.ai") {
		affinity = "openrouter"
	}
	return responsesCompat{
		supportsDeveloperRole:           flag("supportsDeveloperRole", true),
		supportsMidConvoSystemMessages:  flag("supportsMidConvoSystemMessages", false),
		sessionAffinityFormat:           str("sessionAffinityFormat", affinity),
		promptCacheKeyMode:              str("promptCacheKeyMode", "auto"),
		supportsLongCacheRetention:      flag("supportsLongCacheRetention", true),
		supportsStrictMode:              flag("supportsStrictMode", false),
		supportsAdditionalTools:         flag("supportsAdditionalTools", false),
		supportsToolSearch:              flag("supportsToolSearch", false),
		supportsExplicitPromptCacheMode: flag("supportsExplicitPromptCacheMode", false),
		supportsMaxOutputTokens:         flag("supportsMaxOutputTokens", true),
		supportsMidConvoEffort:          flag("supportsMidConvoEffort", false),
	}
}

func isChatGPTSignIn(model *piModel, apiKey *string) bool {
	return model.Provider == "openai" && model.BaseURL == "https://api.openai.com/v1" && apiKey != nil && !strings.HasPrefix(*apiKey, "sk-")
}

// responsesOptions is the stream() option bag streamSimple builds.
type responsesOptions struct {
	piStreamOptions
	maxTokens       int
	reasoningEffort string
	// promptMode is Mistral's prompt_mode for reasoning models without a
	// thinking level map.
	promptMode string
	// codexEvents reports response.failed with Codex's own message shape.
	codexEvents bool
}

// streamOpenAIResponses is openai-responses.js streamSimple.
func streamOpenAIResponses(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
	if options.APIKey == nil || *options.APIKey == "" {
		if !headerPresent(options.Headers, "authorization") && !headerPresent(options.Headers, "cf-aig-authorization") {
			return setupError(model, fmt.Errorf("No API key for provider: %s", model.Provider), options.Signal)
		}
	}
	opts := responsesOptions{piStreamOptions: options, maxTokens: buildBaseMaxTokens(model, messages, options)}
	if options.Reasoning != "" {
		if level := clampThinkingLevel(model, options.Reasoning); level != "off" {
			opts.reasoningEffort = level
		}
	}
	return responsesStream(client, model, messages, opts)
}

func mappedLevel(model *piModel, level string) string {
	if model.ThinkingLevelMap != nil {
		if v, ok := model.ThinkingLevelMap[level]; ok && v != nil {
			return *v
		}
	}
	return level
}

func responsesStream(client *http.Client, model *piModel, context []*piMessage, options responsesOptions) iter.Seq[piEvent] {
	return func(yield func(piEvent) bool) {
		compat := responsesCompatOf(model)
		normalized := resolveTranscript(context, compat.supportsMidConvoSystemMessages)
		var configurationUpdateEffort *string
		if compat.supportsMidConvoEffort && options.reasoningEffort != "" && !isChatGPTSignIn(model, options.APIKey) {
			configurationUpdateEffort = strPtr(mappedLevel(model, options.reasoningEffort))
		}
		output := emptyAssistant(model, "pending")
		output.ProviderThinkingLevel = configurationUpdateEffort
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
			prefix := model.Provider
			if prefix == "openai" {
				prefix = "OpenAI"
			}
			message := formatProviderError(err, prefix+" API error")
			switch {
			case strings.Contains(message, "subscription_sharing_usage_limit_exceeded"):
				message += "\nCheck your ChatGPT usage: " + chatGPTUsageURL
			case strings.Contains(message, "subscription_sharing_workplace_individual_usage_limit_exceeded"):
				message += "\n" + chatGPTWorkspaceLimitHint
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
		if sessionID != "" {
			if compat.sessionAffinityFormat == "openrouter" {
				headers.set("x-session-id", sessionID)
			} else {
				if compat.sessionAffinityFormat == "openai" {
					headers.set("session-id", sessionID)
				}
				headers.set("x-client-request-id", sessionID)
			}
		}
		headers.merge(options.Headers)
		request := newHeaderList().set("Authorization", "Bearer "+apiKey).set("Content-Type", "application/json").set("Accept", "application/json")
		request.merge(headers)
		params, err := responsesParams(model, normalized, options, compat, retention, configurationUpdateEffort)
		if err != nil {
			fail(err)
			return
		}
		response, err := postStream(client, options.Signal, options.TimeoutMs, strings.TrimRight(model.BaseURL, "/")+"/responses", request, params)
		if err != nil {
			fail(openAISDKError(err, options.Signal))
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
			fail(&piError{message: "OpenAI Responses stream ended without a stop reason"})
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

// responsesParams is openai-responses.js buildParams.
func responsesParams(model *piModel, context []*piMessage, options responsesOptions, compat responsesCompat, retention string, configurationUpdateEffort *string) (*jsObject, error) {
	input, requestTools, err := renderResponsesTranscript(model, context, compat, configurationUpdateEffort)
	if err != nil {
		return nil, err
	}
	omit := isChatGPTSignIn(model, options.APIKey)
	params := newJSObject().set("model", model.ID).set("input", input).set("stream", true)
	if retention != "none" && compat.promptCacheKeyMode != "disabled" && options.SessionID != "" {
		params.set("prompt_cache_key", clampRunes(options.SessionID, 64))
	}
	if !omit {
		if retention == "long" && compat.supportsLongCacheRetention && !compat.supportsExplicitPromptCacheMode {
			params.set("prompt_cache_retention", "24h")
		}
		if compat.supportsExplicitPromptCacheMode {
			if retention == "none" {
				params.set("prompt_cache_options", newJSObject().set("mode", "explicit"))
			} else if retention == "long" && compat.supportsLongCacheRetention {
				params.set("prompt_cache_options", newJSObject().set("ttl", "30m"))
			}
		}
	}
	params.set("store", false)
	if options.maxTokens > 0 && compat.supportsMaxOutputTokens && !omit {
		params.set("max_output_tokens", float64(max(options.maxTokens, openAIResponsesMinOutputTokens)))
	}
	if options.Temperature != nil && !omit {
		params.set("temperature", *options.Temperature)
	}
	if len(requestTools) > 0 {
		params.set("tools", responsesTools(requestTools, compat, false))
	}
	if model.Reasoning {
		if options.reasoningEffort != "" {
			effort := mappedLevel(model, options.reasoningEffort)
			if configurationUpdateEffort != nil {
				effort = configurationUpdateRequestLevel
			}
			params.set("reasoning", newJSObject().set("effort", effort).set("summary", "auto"))
			params.set("include", []any{"reasoning.encrypted_content"})
		} else if model.Provider != "github-copilot" {
			off, present := model.ThinkingLevelMap["off"]
			if !present || off != nil {
				effort := "none"
				if off != nil {
					effort = *off
				}
				params.set("reasoning", newJSObject().set("effort", effort))
			}
		}
		if model.Provider == "xai" {
			params.set("include", []any{"reasoning.encrypted_content"})
		}
	}
	return params, nil
}

// responsesTools is openai-responses-shared.js convertResponsesTools (JSON
// schema tools only).
func responsesTools(tools []piTool, compat responsesCompat, toolSearchResult bool) []any {
	out := make([]any, len(tools))
	for i, tool := range tools {
		params, err := jsParse(tool.Parameters)
		if err != nil {
			params = undefinedValue{}
		}
		fn := newJSObject().set("type", "function").set("name", tool.Name).set("description", tool.Description).set("parameters", params)
		if toolSearchResult {
			fn.set("defer_loading", true)
		}
		if compat.explicitStrictNull {
			fn.set("strict", nil)
		} else if compat.supportsStrictMode {
			fn.set("strict", false)
		}
		out[i] = fn
	}
	return out
}

func responsesToolSupport(compat responsesCompat) string {
	if compat.supportsMidConvoSystemMessages && compat.supportsAdditionalTools {
		return "changes"
	}
	if compat.supportsToolSearch {
		return "additions"
	}
	return "none"
}

var (
	responsesIDChars       = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
	responsesTrailingUnder = regexp.MustCompile(`_+$`)
)

func normalizeResponsesIDPart(part string) string {
	sanitized := responsesIDChars.ReplaceAllString(part, "_")
	if len(sanitized) > 64 {
		sanitized = sanitized[:64]
	}
	return responsesTrailingUnder.ReplaceAllString(sanitized, "")
}

type textSignature struct {
	id    string
	phase string
}

func encodeTextSignatureV1(id, phase string) string {
	o := newJSObject().set("v", float64(1)).set("id", id)
	if phase != "" {
		o.set("phase", phase)
	}
	return jsStringify(o)
}

func parseTextSignature(signature *string) *textSignature {
	if signature == nil || *signature == "" {
		return nil
	}
	if strings.HasPrefix(*signature, "{") {
		if parsed, err := jsParse([]byte(*signature)); err == nil {
			v, _ := numField(parsed, "v")
			id, isString := strField(parsed, "id")
			if v == 1 && isString {
				phase, _ := strField(parsed, "phase")
				if phase != "commentary" && phase != "final_answer" {
					phase = ""
				}
				return &textSignature{id: id, phase: phase}
			}
		}
	}
	return &textSignature{id: *signature}
}

func responsesToolResultOutput(model *piModel, content []piContent) any {
	text := contentText(content, "\n")
	var images []piContent
	for _, c := range content {
		if c.Type == piImage {
			images = append(images, c)
		}
	}
	hasText := strings.TrimSpace(text) != ""
	if len(images) == 0 || !model.hasInput("image") {
		switch {
		case hasText:
			return text
		case len(images) > 0:
			return "(see attached image)"
		default:
			return "(no tool output)"
		}
	}
	var out []any
	if hasText {
		out = append(out, newJSObject().set("type", "input_text").set("text", text))
	}
	for _, image := range images {
		out = append(out, newJSObject().set("type", "input_image").set("detail", "auto").set("image_url", "data:"+image.MimeType+";base64,"+image.Data))
	}
	return out
}

func renderIncrementalToolsNotice(unavailable []string) string {
	notice := "This is an incremental tools update. Previously declared tools remain available unless explicitly marked unavailable. A tool declared again here is available again, and its latest definition replaces the earlier one."
	if len(unavailable) > 0 {
		return notice + "\nStill unavailable: " + strings.Join(unavailable, ", ") + "."
	}
	return notice
}

func renderToolRemovalNotice(names []string) string {
	lines := make([]string, len(names))
	for i, name := range names {
		lines[i] = "- " + name
	}
	return "The following tools are no longer available. Do not call them:\n" + strings.Join(lines, "\n")
}

// renderResponsesTranscript is openai-responses-shared.js
// renderResponsesTranscript (effortBaseline "initial" is never requested by
// openai-responses.js and is not ported).
func renderResponsesTranscript(model *piModel, context []*piMessage, compat responsesCompat, configurationUpdateEffort *string) ([]any, []piTool, error) {
	return renderResponsesTranscriptFor(model, context, compat, configurationUpdateEffort, openAIToolCallProviders)
}

// renderResponsesTranscriptFor is renderResponsesTranscript with the caller's
// tool-call provider set (Azure adds itself; Codex does not).
func renderResponsesTranscriptFor(model *piModel, context []*piMessage, compat responsesCompat, configurationUpdateEffort *string, toolCallProviders map[string]bool) ([]any, []piTool, error) {
	normalizeToolCallID := func(id string, _ *piModel, source *piMessage) string {
		if !toolCallProviders[model.Provider] || !strings.Contains(id, "|") {
			return normalizeResponsesIDPart(id)
		}
		parts := strings.Split(id, "|")
		callID := normalizeResponsesIDPart(parts[0])
		itemID := parts[1]
		var normalizedItem string
		if source.Provider != model.Provider || source.API != model.API {
			normalizedItem = "fc_" + shortHash(itemID)
			if len(normalizedItem) > 64 {
				normalizedItem = normalizedItem[:64]
			}
		} else {
			normalizedItem = normalizeResponsesIDPart(itemID)
		}
		if !strings.HasPrefix(normalizedItem, "fc_") {
			normalizedItem = normalizeResponsesIDPart("fc_" + normalizedItem)
		}
		return callID + "|" + normalizedItem
	}
	transformed := transformMessages(context, model, normalizeToolCallID)
	toolSupport := responsesToolSupport(compat)
	tt := resolveTranscriptTools(context, toolSupport)
	instructionRole := "system"
	if model.Reasoning && compat.supportsDeveloperRole {
		instructionRole = "developer"
	}
	var messages []any
	declaredAdditional := false
	var unavailable []string
	removeUnavailable := func(name string) {
		unavailable = removeString(unavailable, name)
	}
	addUnavailable := func(name string) {
		for _, n := range unavailable {
			if n == name {
				return
			}
		}
		unavailable = append(unavailable, name)
	}
	appendToolAdditions := func(message *piMessage, seed string) {
		for _, tool := range message.ToolsAdded {
			removeUnavailable(tool.Name)
		}
		if len(message.ToolsAdded) == 0 {
			return
		}
		if toolSupport == "changes" {
			if declaredAdditional {
				messages = append(messages, newJSObject().set("role", instructionRole).set("content", renderIncrementalToolsNotice(unavailable)))
			}
			declaredAdditional = true
			messages = append(messages, newJSObject().set("type", "additional_tools").set("role", "developer").set("tools", responsesTools(message.ToolsAdded, compat, false)))
			return
		}
		if toolSupport != "additions" {
			return
		}
		names := make([]string, len(message.ToolsAdded))
		for i, tool := range message.ToolsAdded {
			names[i] = tool.Name
		}
		callID := "pi_tool_load_" + shortHash(seed+":"+strings.Join(names, ","))
		messages = append(messages,
			newJSObject().set("type", "tool_search_call").set("call_id", callID).set("execution", "client").set("status", "completed").
				set("arguments", newJSObject().set("query", strings.Join(names, " ")).set("limit", float64(len(names)))),
			newJSObject().set("type", "tool_search_output").set("call_id", callID).set("execution", "client").set("status", "completed").
				set("tools", responsesTools(message.ToolsAdded, compat, true)))
	}
	msgIndex, sourceIndex, systemIndex := 0, 0, 0
	for _, msg := range transformed {
		leading := sourceIndex == 0 && msg.Role == roleSystem
		sourceIndex++
		switch msg.Role {
		case roleSystem:
			anchors := systemIndex >= tt.folded
			systemIndex++
			if anchors {
				appendToolAdditions(msg, fmt.Sprintf("system:%d", msgIndex))
			}
			parts := []string{systemMessageText(msg)}
			if anchors {
				added := map[string]bool{}
				for _, tool := range msg.ToolsAdded {
					added[tool.Name] = true
				}
				var removed []string
				for _, name := range msg.ToolsRemoved {
					if !added[name] {
						removed = append(removed, name)
					}
				}
				if len(removed) > 0 {
					parts = append(parts, renderToolRemovalNotice(removed))
				}
				for _, name := range removed {
					addUnavailable(name)
				}
			}
			var kept []string
			for _, p := range parts {
				if p != "" {
					kept = append(kept, p)
				}
			}
			if text := strings.Join(kept, "\n\n"); text != "" {
				messages = append(messages, newJSObject().set("role", instructionRole).set("content", text))
			}
		case roleUser:
			if msg.UserText != nil {
				messages = append(messages, newJSObject().set("role", "user").set("content", []any{newJSObject().set("type", "input_text").set("text", *msg.UserText)}))
				break
			}
			var content []any
			for _, item := range msg.Content {
				if item.Type == piText {
					content = append(content, newJSObject().set("type", "input_text").set("text", item.Text))
				} else {
					content = append(content, newJSObject().set("type", "input_image").set("detail", "auto").set("image_url", "data:"+item.MimeType+";base64,"+item.Data))
				}
			}
			if len(content) == 0 {
				continue
			}
			messages = append(messages, newJSObject().set("role", "user").set("content", content))
		case roleAssistant:
			var out []any
			sameProviderAPI := msg.Provider == model.Provider && msg.API == model.API
			sameModel := sameProviderAPI && msg.Model == model.ID
			differentModel := sameProviderAPI && msg.Model != model.ID
			textIndex := 0
			for _, block := range msg.Content {
				switch block.Type {
				case piThinking:
					if block.ThinkingSignature != nil && *block.ThinkingSignature != "" {
						item, err := jsonParse(*block.ThinkingSignature)
						if err != nil {
							return nil, nil, err
						}
						out = append(out, item)
					}
				case piText:
					sig := parseTextSignature(block.TextSignature)
					fallback := fmt.Sprintf("msg_pi_%d", msgIndex)
					if textIndex > 0 {
						fallback = fmt.Sprintf("msg_pi_%d_%d", msgIndex, textIndex)
					}
					textIndex++
					id, phase := "", ""
					if sig != nil {
						id, phase = sig.id, sig.phase
					}
					if id == "" {
						id = fallback
					} else if jsLen(id) > 64 {
						id = "msg_" + shortHash(id)
					}
					item := newJSObject().set("type", "message").set("role", "assistant").
						set("content", []any{newJSObject().set("type", "output_text").set("text", block.Text).set("annotations", []any{})}).
						set("status", "completed").set("id", id)
					if phase != "" {
						item.set("phase", phase)
					}
					out = append(out, item)
				case piToolCall:
					callID, itemID, _ := strings.Cut(block.ID, "|")
					if differentModel || !strings.HasPrefix(itemID, "fc_") {
						itemID = ""
					}
					item := newJSObject().set("type", "function_call")
					if itemID != "" {
						item.set("id", itemID)
					}
					item.set("call_id", callID).set("name", block.Name).set("status", "completed")
					if sameModel && block.Namespace != nil {
						item.set("namespace", *block.Namespace)
					}
					args := block.Arguments
					if args == nil {
						args = newJSObject()
					}
					item.set("arguments", jsStringify(args))
					out = append(out, item)
				}
			}
			if len(out) == 0 {
				continue
			}
			if configurationUpdateEffort != nil && sameModel && msg.ProviderThinkingLevel != nil {
				messages = append(messages, configurationUpdate(*msg.ProviderThinkingLevel))
			}
			messages = append(messages, out...)
		case roleToolResult:
			callID, _, _ := strings.Cut(msg.ToolCallID, "|")
			messages = append(messages, newJSObject().set("type", "function_call_output").set("call_id", callID).set("output", responsesToolResultOutput(model, msg.Content)))
		}
		if !leading {
			msgIndex++
		}
	}
	if configurationUpdateEffort != nil {
		messages = append(messages, configurationUpdate(*configurationUpdateEffort))
	}
	if messages == nil {
		messages = []any{}
	}
	return messages, tt.requestTools, nil
}

func configurationUpdate(effort string) *jsObject {
	return newJSObject().set("type", "configuration_update").set("reasoning", newJSObject().set("effort", effort))
}

type responsesSlot struct {
	kind  string
	index int
	text  string // accumulated tool arguments
}

// responsesEventSource yields one decoded Responses event at a time and returns
// the error that stopped it. The HTTP transport parses SSE frames; the Codex
// WebSocket transport yields the JSON frames it receives.
type responsesEventSource func(yield func(event any) bool) error

// processResponsesStream is openai-responses-shared.js processResponsesStream
// over an SSE body.
func processResponsesStream(response *http.Response, output *piMessage, push func(piEvent), stopped func() bool, options responsesOptions) error {
	source := func(yield func(event any) bool) error {
		var parseErr error
		readErr := readSSE(response.Body, func(ev sseEvent) bool {
			if stopped() {
				return false
			}
			if ev.data == "[DONE]" || ev.data == "" {
				return true
			}
			event, err := jsonParse(ev.data)
			if err != nil {
				parseErr = err
				return false
			}
			return yield(event)
		})
		if parseErr != nil {
			// A malformed frame is reported as itself; pi-ai's parse error is
			// not a transport failure.
			return &responsesParseError{parseErr}
		}
		return readErr
	}
	return processResponsesEvents(source, output, push, stopped, options, func(err error) error {
		var parseErr *responsesParseError
		if errors.As(err, &parseErr) {
			return parseErr.err
		}
		return streamReadError(err, options.Signal)
	})
}

// responsesParseError marks a malformed event frame (kept distinct from a
// transport failure).
type responsesParseError struct{ err error }

func (e *responsesParseError) Error() string { return e.err.Error() }
func (e *responsesParseError) Unwrap() error { return e.err }

// processResponsesEvents is the transport-independent half of
// processResponsesStream: it maps a decoded event sequence onto the assistant
// message, whatever carried the events.
func processResponsesEvents(source responsesEventSource, output *piMessage, push func(piEvent), stopped func() bool, options responsesOptions, readError func(error) error) error {
	sawTerminal := false
	slots := map[int]*responsesSlot{}
	unfinished := map[int]bool{}
	reasoningByID := map[string]int{}
	applyPhase := func(item any) {
		if t, _ := strField(item, "type"); t == "message" {
			if phase, _ := strField(item, "phase"); phase == "final_answer" {
				output.StopReason = "stop"
			}
		}
	}
	getSlot := func(outputIndex int, kind string) *responsesSlot {
		if s := slots[outputIndex]; s != nil && s.kind == kind {
			return s
		}
		return nil
	}
	createSlot := func(outputIndex int, item any) *responsesSlot {
		itemType, _ := strField(item, "type")
		switch itemType {
		case "reasoning":
			output.Content = append(output.Content, piContent{Type: piThinking})
			s := &responsesSlot{kind: piThinking, index: len(output.Content) - 1}
			slots[outputIndex] = s
			push(piEvent{Type: "thinking_start", ContentIndex: s.index})
			return s
		case "message":
			applyPhase(item)
			output.Content = append(output.Content, piContent{Type: piText})
			s := &responsesSlot{kind: piText, index: len(output.Content) - 1}
			slots[outputIndex] = s
			push(piEvent{Type: "text_start", ContentIndex: s.index})
			return s
		case "function_call":
			callID, _ := strField(item, "call_id")
			id, _ := strField(item, "id")
			name, _ := strField(item, "name")
			block := piContent{Type: piToolCall, ID: callID + "|" + id, Name: name, Arguments: newJSObject()}
			args, _ := strField(item, "arguments")
			if ns, ok := strField(item, "namespace"); ok {
				block.Namespace = strPtr(ns)
			}
			output.Content = append(output.Content, block)
			s := &responsesSlot{kind: piToolCall, index: len(output.Content) - 1, text: args}
			unfinished[s.index] = true
			slots[outputIndex] = s
			push(piEvent{Type: "toolcall_start", ContentIndex: s.index, ToolID: block.ID, ToolName: name})
			return s
		}
		return nil
	}
	pushThinking := func(outputIndex int, delta string) {
		if s := getSlot(outputIndex, piThinking); s != nil {
			output.Content[s.index].Thinking += delta
			push(piEvent{Type: "thinking_delta", ContentIndex: s.index, Delta: delta})
		}
	}
	pushText := func(outputIndex int, delta string) {
		if s := getSlot(outputIndex, piText); s != nil {
			output.Content[s.index].Text += delta
			push(piEvent{Type: "text_delta", ContentIndex: s.index, Delta: delta})
		}
	}
	finalize := func(resp any) {
		sawTerminal = true
		if items, ok := arrField(resp, "output"); ok {
			for _, item := range items {
				if t, _ := strField(item, "type"); t != "reasoning" {
					continue
				}
				encrypted, _ := anyField(item, "encrypted_content")
				if !jsTruthy(encrypted) {
					continue
				}
				id, _ := strField(item, "id")
				index, ok := reasoningByID[id]
				if !ok || output.Content[index].ThinkingSignature == nil {
					continue
				}
				stored, err := jsParse([]byte(*output.Content[index].ThinkingSignature))
				storedObj, isObj := stored.(*jsObject)
				if err != nil || !isObj {
					continue
				}
				if existing, _ := storedObj.get("encrypted_content"); jsTruthy(existing) {
					continue
				}
				storedObj.set("encrypted_content", encrypted)
				output.Content[index].ThinkingSignature = strPtr(jsStringify(storedObj))
			}
		}
		if id, ok := strField(resp, "id"); ok && id != "" {
			output.ResponseID = strPtr(id)
		}
		if usage := objField(resp, "usage"); usage != nil {
			details := objField(usage, "input_tokens_details")
			cached := int(numOr(details, "cached_tokens"))
			written := int(numOr(details, "cache_write_tokens"))
			output.Usage = piUsage{
				Input:       max(0, int(numOr(usage, "input_tokens"))-cached-written),
				Output:      int(numOr(usage, "output_tokens")),
				CacheRead:   cached,
				CacheWrite:  written,
				TotalTokens: int(numOr(usage, "total_tokens")),
			}
		}
		status, _ := strField(resp, "status")
		reason, _ := strField(objField(resp, "incomplete_details"), "reason")
		output.ErrorMessage = nil
		switch status {
		case "", "completed", "in_progress", "queued":
			output.StopReason = "stop"
		case "incomplete":
			if reason == "max_output_tokens" {
				output.StopReason = "length"
			} else {
				output.StopReason = "error"
				message := "Response incomplete without a provider reason"
				if reason != "" {
					message = "Response incomplete: " + reason
				}
				output.ErrorMessage = &message
			}
		case "failed", "cancelled":
			output.StopReason = "error"
		default:
			output.StopReason = "error"
			output.ErrorMessage = strPtr("Unhandled stop reason: " + status)
		}
		if output.StopReason == "stop" {
			for _, block := range output.Content {
				if block.Type == piToolCall {
					output.StopReason = "toolUse"
					break
				}
			}
		}
	}
	var streamErr error
	handle := func(event any) bool {
		eventType, _ := strField(event, "type")
		outputIndex := int(numOr(event, "output_index"))
		delta, _ := strField(event, "delta")
		switch eventType {
		case "response.created":
			if id, ok := strField(objField(event, "response"), "id"); ok {
				output.ResponseID = strPtr(id)
			}
		case "response.output_item.added":
			item, _ := anyField(event, "item")
			createSlot(outputIndex, item)
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			pushThinking(outputIndex, delta)
		case "response.reasoning_summary_part.done":
			pushThinking(outputIndex, "\n\n")
		case "response.output_text.delta", "response.refusal.delta":
			pushText(outputIndex, delta)
		case "response.function_call_arguments.delta":
			if s := getSlot(outputIndex, piToolCall); s != nil {
				s.text += delta
				push(piEvent{Type: "toolcall_delta", ContentIndex: s.index, Delta: delta})
			}
		case "response.function_call_arguments.done":
			if s := getSlot(outputIndex, piToolCall); s != nil {
				full, _ := strField(event, "arguments")
				if strings.HasPrefix(full, s.text) {
					rest := full[len(s.text):]
					s.text = full
					if rest != "" {
						push(piEvent{Type: "toolcall_delta", ContentIndex: s.index, Delta: rest})
					}
				} else {
					s.text = full
				}
			}
		case "response.output_item.done":
			item, _ := anyField(event, "item")
			applyPhase(item)
			s := slots[outputIndex]
			if s == nil {
				s = createSlot(outputIndex, item)
			}
			itemType, _ := strField(item, "type")
			switch {
			case itemType == "reasoning" && s != nil && s.kind == piThinking:
				block := &output.Content[s.index]
				joined := func(key string) string {
					arr, _ := arrField(item, key)
					parts := make([]string, len(arr))
					for i, part := range arr {
						parts[i], _ = strField(part, "text")
					}
					return strings.Join(parts, "\n\n")
				}
				if summary := joined("summary"); summary != "" {
					block.Thinking = summary
				} else if content := joined("content"); content != "" {
					block.Thinking = content
				}
				block.ThinkingSignature = strPtr(jsStringify(item))
				id, _ := strField(item, "id")
				reasoningByID[id] = s.index
				push(piEvent{Type: "thinking_end", ContentIndex: s.index, Content: block.Thinking})
				delete(slots, outputIndex)
			case itemType == "message" && s != nil && s.kind == piText:
				block := &output.Content[s.index]
				content, _ := arrField(item, "content")
				var text strings.Builder
				for _, part := range content {
					if t, _ := strField(part, "type"); t == "output_text" {
						v, _ := strField(part, "text")
						text.WriteString(v)
					} else {
						v, _ := strField(part, "refusal")
						text.WriteString(v)
					}
				}
				block.Text = text.String()
				id, _ := strField(item, "id")
				phase, _ := strField(item, "phase")
				block.TextSignature = strPtr(encodeTextSignatureV1(id, phase))
				push(piEvent{Type: "text_end", ContentIndex: s.index, Content: block.Text})
				delete(slots, outputIndex)
			case itemType == "function_call" && s != nil && s.kind == piToolCall:
				if args, ok := strField(item, "arguments"); ok && args != "" {
					s.text = args
				}
				block := &output.Content[s.index]
				block.Arguments, block.ArgumentsError = parseToolCallArguments(s.text)
				if ns, ok := strField(item, "namespace"); ok {
					block.Namespace = strPtr(ns)
				}
				delete(unfinished, s.index)
				call := *block
				push(piEvent{Type: "toolcall_end", ContentIndex: s.index, ToolCall: &call})
				delete(slots, outputIndex)
			}
		case "response.completed", "response.incomplete", "response.done":
			resp, _ := anyField(event, "response")
			finalize(resp)
		case "error":
			code := fieldOrUndefined(event, "code")
			message := fieldOrUndefined(event, "message")
			streamErr = &piError{message: "Error Code " + jsTemplate(code) + ": " + jsTemplate(message)}
			return false
		case "response.failed":
			sawTerminal = true
			resp := objField(event, "response")
			errObj := objField(resp, "error")
			if options.codexEvents {
				// mapCodexEvents throws `message || "Codex response failed"`.
				if message, ok := strField(errObj, "message"); ok && message != "" {
					streamErr = &piError{message: message}
				} else {
					streamErr = &piError{message: "Codex response failed"}
				}
				return false
			}
			reason, _ := strField(objField(resp, "incomplete_details"), "reason")
			var message string
			switch {
			case errObj != nil:
				code, _ := anyField(errObj, "code")
				msg, _ := anyField(errObj, "message")
				codeText, msgText := "unknown", "no message"
				if jsTruthy(code) {
					codeText = jsTemplate(code)
				}
				if jsTruthy(msg) {
					msgText = jsTemplate(msg)
				}
				message = codeText + ": " + msgText
			case reason != "":
				message = "incomplete: " + reason
			default:
				message = "Unknown error (no error details in response)"
			}
			streamErr = &piError{message: message}
			return false
		}
		return !stopped()
	}
	srcErr := source(handle)
	if streamErr != nil {
		return streamErr
	}
	if srcErr != nil {
		return readError(srcErr)
	}
	if stopped() {
		return nil
	}
	if !sawTerminal {
		return &piError{message: "OpenAI Responses stream ended before a terminal response event"}
	}
	if output.StopReason == "toolUse" {
		for index := range output.Content {
			if unfinished[index] {
				block := output.Content[index]
				return &piError{message: fmt.Sprintf("OpenAI Responses stream completed with an unfinished tool call: %s (%s)", block.Name, block.ID)}
			}
		}
	}
	return nil
}

// jsTemplate is `${value}` string interpolation of a JSON value.
func jsTemplate(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return jsNumber(v)
	case bool:
		if v {
			return "true"
		}
		return "false"
	case nil:
		return "null"
	case undefinedValue:
		return "undefined"
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			if item != nil && !isUndefined(item) {
				parts[i] = jsTemplate(item)
			}
		}
		return strings.Join(parts, ",")
	default:
		return "[object Object]"
	}
}
