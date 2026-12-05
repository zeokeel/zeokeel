// Go-only port of pi-ai 1.7.0 api/google-generative-ai.js and
// api/google-shared.js over the Gemini REST surface @google/genai calls
// (POST {baseUrl}/models/{id}:streamGenerateContent?alt=sse). DSH reaches it
// through @earendil-works/pi-ai; no DSH file. Tool choice, strict tool
// sampling and cost are not ported.

package llmpiai

import (
	"errors"
	"fmt"
	"iter"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var googleToolCallCounter atomic.Int64

// resetGoogleToolCallCounter restarts the synthesized tool-call id sequence
// (tests): the recording this build is compared against was produced by a
// fresh process, where the first fallback id ends in `_1`.
func resetGoogleToolCallCounter() { googleToolCallCounter.Store(0) }

type googleThinking struct {
	enabled      bool
	level        string
	budgetTokens *float64
}

// streamGoogleGenerativeAI is google-generative-ai.js streamSimple.
func streamGoogleGenerativeAI(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
	if options.APIKey == nil || *options.APIKey == "" {
		return setupError(model, fmt.Errorf("No API key for provider: %s", model.Provider), options.Signal)
	}
	maxTokens := buildBaseMaxTokens(model, messages, options)
	thinking := googleThinking{}
	if options.Reasoning != "" {
		if clamped := clampThinkingLevel(model, options.Reasoning); clamped != "off" {
			resolved, err := resolveGoogleThinkingLevel(model, clamped)
			if err != nil {
				return setupError(model, err, options.Signal)
			}
			thinking.enabled = true
			if usesGoogleThinkingLevel(model) {
				thinking.level = strings.ToUpper(resolved)
			} else {
				budget := googleBudget(model, resolved, options.ThinkingBudgets)
				thinking.budgetTokens = &budget
			}
		}
	}
	return googleStream(client, model, messages, options, maxTokens, thinking)
}

func resolveGoogleThinkingLevel(model *piModel, level string) (string, error) {
	resolved := level
	mappedText := "undefined"
	if model.ThinkingLevelMap != nil {
		if mapped, ok := model.ThinkingLevelMap[level]; ok {
			if mapped != nil {
				resolved = strings.ToLower(*mapped)
				mappedText = *mapped
			} else {
				mappedText = "null"
			}
		}
	}
	switch resolved {
	case "minimal", "low", "medium", "high", "xhigh":
		return resolved, nil
	}
	return "", fmt.Errorf("Unsupported Google thinking level mapping for %s/%s: %s -> %s", model.Provider, model.ID, level, mappedText)
}

var (
	gemini3Pattern       = regexp.MustCompile(`gemini-3(?:\.\d+)?-(?:pro|flash)`)
	gemma4Pattern        = regexp.MustCompile(`gemma-?4`)
	geminiVersionPattern = regexp.MustCompile(`gemini(?:-live)?-(\d+)`)
)

func geminiMajorVersion(id string) (int, bool) {
	match := geminiVersionPattern.FindStringSubmatch(strings.ToLower(id))
	if match == nil {
		return 0, false
	}
	n, err := strconv.Atoi(match[1])
	return n, err == nil
}

func usesGoogleThinkingLevel(model *piModel) bool {
	id := strings.ToLower(model.ID)
	major, _ := geminiMajorVersion(id)
	return gemini3Pattern.MatchString(id) || major >= 4 || id == "gemini-flash-latest" || id == "gemini-flash-lite-latest" || gemma4Pattern.MatchString(id)
}

func googleBudget(model *piModel, resolved string, custom map[string]float64) float64 {
	level := resolved
	if level == "xhigh" {
		level = "high"
	}
	if v, ok := custom[level]; ok {
		return v
	}
	var table map[string]float64
	switch {
	case strings.Contains(model.ID, "2.5-pro"):
		table = map[string]float64{"minimal": 128, "low": 2048, "medium": 8192, "high": 32768}
	case strings.Contains(model.ID, "2.5-flash-lite"):
		table = map[string]float64{"minimal": 512, "low": 2048, "medium": 8192, "high": 24576}
	case strings.Contains(model.ID, "2.5-flash"):
		table = map[string]float64{"minimal": 128, "low": 2048, "medium": 8192, "high": 24576}
	default:
		return -1
	}
	return table[level]
}

func disabledGoogleThinkingConfig(model *piModel) *jsObject {
	if !usesGoogleThinkingLevel(model) {
		return newJSObject().set("thinkingBudget", float64(0))
	}
	fallback := clampThinkingLevel(model, "off")
	if fallback == "off" {
		return newJSObject().set("thinkingBudget", float64(0))
	}
	resolved, err := resolveGoogleThinkingLevel(model, fallback)
	if err != nil {
		return newJSObject().set("thinkingBudget", float64(0))
	}
	return newJSObject().set("thinkingLevel", strings.ToUpper(resolved))
}

var base64SignaturePattern = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)

func resolveThoughtSignature(same bool, signature *string) string {
	if !same || signature == nil || *signature == "" || len(*signature)%4 != 0 || !base64SignaturePattern.MatchString(*signature) {
		return ""
	}
	return *signature
}

func requiresToolCallID(id string) bool {
	major, ok := geminiMajorVersion(id)
	return strings.HasPrefix(id, "claude-") || strings.HasPrefix(id, "gpt-oss-") || (ok && major >= 3)
}

func supportsMultimodalFunctionResponse(id string) bool {
	if major, ok := geminiMajorVersion(id); ok {
		return major >= 3
	}
	return true
}

var googleIDChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// googleContents is google-shared.js convertMessages (context is already
// collapsed; the leading system message is dropped).
func googleContents(model *piModel, context []*piMessage) []any {
	conversation := context
	if len(conversation) > 0 && conversation[0].Role == roleSystem {
		conversation = conversation[1:]
	}
	normalize := func(id string, _ *piModel, _ *piMessage) string {
		if !requiresToolCallID(model.ID) {
			return id
		}
		return jsSlice(googleIDChars.ReplaceAllString(id, "_"), 64)
	}
	inline := func(c piContent) *jsObject {
		return newJSObject().set("inlineData", newJSObject().set("mimeType", c.MimeType).set("data", c.Data))
	}
	var contents []*jsObject
	for _, msg := range transformMessages(conversation, model, normalize) {
		switch msg.Role {
		case roleUser:
			var parts []any
			if msg.UserText != nil {
				parts = []any{newJSObject().set("text", *msg.UserText)}
			} else {
				for _, item := range msg.Content {
					if item.Type == piText {
						parts = append(parts, newJSObject().set("text", item.Text))
					} else {
						parts = append(parts, inline(item))
					}
				}
			}
			if len(parts) == 0 {
				continue
			}
			contents = append(contents, newJSObject().set("role", "user").set("parts", parts))
		case roleAssistant:
			var parts []any
			same := msg.Provider == model.Provider && msg.Model == model.ID
			for _, block := range msg.Content {
				switch block.Type {
				case piText:
					sig := resolveThoughtSignature(same, block.TextSignature)
					if strings.TrimSpace(block.Text) == "" && sig == "" {
						continue
					}
					part := newJSObject().set("text", block.Text)
					if sig != "" {
						part.set("thoughtSignature", sig)
					}
					parts = append(parts, part)
				case piThinking:
					if same {
						sig := resolveThoughtSignature(same, block.ThinkingSignature)
						if strings.TrimSpace(block.Thinking) == "" && sig == "" {
							continue
						}
						part := newJSObject().set("thought", true).set("text", block.Thinking)
						if sig != "" {
							part.set("thoughtSignature", sig)
						}
						parts = append(parts, part)
					} else {
						if strings.TrimSpace(block.Thinking) == "" {
							continue
						}
						parts = append(parts, newJSObject().set("text", block.Thinking))
					}
				case piToolCall:
					sig := resolveThoughtSignature(same, block.ThoughtSignature)
					args := block.Arguments
					if args == nil {
						args = newJSObject()
					}
					call := newJSObject().set("name", block.Name).set("args", args)
					if requiresToolCallID(model.ID) {
						call.set("id", block.ID)
					}
					part := newJSObject().set("functionCall", call)
					if sig != "" {
						part.set("thoughtSignature", sig)
					}
					parts = append(parts, part)
				}
			}
			if len(parts) == 0 {
				continue
			}
			contents = append(contents, newJSObject().set("role", "model").set("parts", parts))
		case roleToolResult:
			text := contentText(msg.Content, "\n")
			var images []any
			if model.hasInput("image") {
				for _, c := range msg.Content {
					if c.Type == piImage {
						images = append(images, inline(c))
					}
				}
			}
			hasText := strings.TrimSpace(text) != ""
			hasImages := len(images) > 0
			multimodal := supportsMultimodalFunctionResponse(model.ID)
			value := ""
			if hasText {
				value = text
			} else if hasImages {
				value = "(see attached image)"
			}
			key := "output"
			if msg.IsError {
				key = "error"
			}
			response := newJSObject().set("name", msg.ToolName).set("response", newJSObject().set(key, value))
			if hasImages && multimodal {
				response.set("parts", images)
			}
			if requiresToolCallID(model.ID) {
				response.set("id", msg.ToolCallID)
			}
			part := newJSObject().set("functionResponse", response)
			appended := false
			if n := len(contents); n > 0 {
				last := contents[n-1]
				if role, _ := strField(last, "role"); role == "user" {
					lastParts, _ := arrField(last, "parts")
					for _, p := range lastParts {
						if objField(p, "functionResponse") != nil {
							last.set("parts", append(lastParts, part))
							appended = true
							break
						}
					}
				}
			}
			if !appended {
				contents = append(contents, newJSObject().set("role", "user").set("parts", []any{part}))
			}
			if hasImages && !multimodal {
				contents = append(contents, newJSObject().set("role", "user").set("parts", append([]any{newJSObject().set("text", "Tool result image:")}, images...)))
			}
		}
	}
	out := make([]any, len(contents))
	for i, c := range contents {
		out[i] = c
	}
	return out
}

var (
	jsonSchemaNameMaps   = map[string]bool{"properties": true, "patternProperties": true, "$defs": true, "definitions": true, "dependentSchemas": true, "dependencies": true}
	jsonSchemaSubschemas = map[string]bool{"additionalProperties": true, "unevaluatedProperties": true, "propertyNames": true, "items": true, "prefixItems": true, "additionalItems": true, "unevaluatedItems": true, "contains": true, "allOf": true, "anyOf": true, "oneOf": true, "not": true, "if": true, "then": true, "else": true, "contentSchema": true}
)

// rewriteConstAsEnum is google-shared.js rewriteConstAsEnum.
func rewriteConstAsEnum(schema any, nameMap bool) any {
	if arr, ok := schema.([]any); ok {
		out := make([]any, len(arr))
		for i, item := range arr {
			out[i] = rewriteConstAsEnum(item, false)
		}
		return out
	}
	obj, ok := schema.(*jsObject)
	if !ok || obj == nil {
		return schema
	}
	result := newJSObject()
	for _, key := range obj.ordered() {
		value, _ := obj.get(key)
		switch {
		case nameMap || jsonSchemaSubschemas[key]:
			result.set(key, rewriteConstAsEnum(value, false))
		case jsonSchemaNameMaps[key]:
			result.set(key, rewriteConstAsEnum(value, true))
		default:
			result.set(key, value)
		}
	}
	if !nameMap {
		if value, has := result.get("const"); has {
			if enum, hasEnum := result.get("enum"); !hasEnum || isUndefined(enum) {
				switch value.(type) {
				case string, float64:
					result.delete("const")
					result.set("enum", []any{value})
				}
			}
		}
	}
	return result
}

func googleTools(tools []piTool) []any {
	declarations := make([]any, len(tools))
	for i, tool := range tools {
		params, err := jsParse(tool.Parameters)
		if err != nil {
			params = undefinedValue{}
		}
		declarations[i] = newJSObject().set("name", tool.Name).set("description", tool.Description).set("parametersJsonSchema", rewriteConstAsEnum(params, false))
	}
	return []any{newJSObject().set("functionDeclarations", declarations)}
}

// reorderKeys rebuilds obj with the named keys first, in the given order; any
// other keys follow in their original order.
func reorderKeys(obj *jsObject, order ...string) *jsObject {
	if obj == nil {
		return obj
	}
	out := newJSObject()
	for _, key := range order {
		if value, ok := obj.get(key); ok {
			out.set(key, value)
		}
	}
	for _, key := range obj.ordered() {
		if _, done := out.get(key); done {
			continue
		}
		value, _ := obj.get(key)
		out.set(key, value)
	}
	return out
}

// googleSDKContents reproduces @google/genai's request converters
// (contentToMldev / partToMldev / functionCallToMldev), which rebuild every
// content, part and function call field by field in the converter's own
// order. The wire bytes carry that order, so the Go body must too.
func googleSDKContents(contents []any) []any {
	return googleSDKContentsFor(contents, true)
}

// googleSDKContentsFor is the same mapping; the Vertex converters pass the
// functionCall object through untouched, so only the mldev path reorders it.
func googleSDKContentsFor(contents []any, reorderFunctionCall bool) []any {
	out := make([]any, 0, len(contents))
	for _, content := range contents {
		obj, ok := content.(*jsObject)
		if !ok {
			out = append(out, content)
			continue
		}
		converted := obj
		if parts, ok := arrField(obj, "parts"); ok {
			rebuilt := make([]any, 0, len(parts))
			for _, part := range parts {
				rebuilt = append(rebuilt, googleSDKPart(part, reorderFunctionCall))
			}
			converted.set("parts", rebuilt)
		}
		out = append(out, reorderKeys(converted, "parts", "role"))
	}
	return out
}

// googleSDKPart is partToMldev for the part fields this build emits.
func googleSDKPart(part any, reorderFunctionCall bool) any {
	obj, ok := part.(*jsObject)
	if !ok {
		return part
	}
	if call, ok := obj.get("functionCall"); ok && reorderFunctionCall {
		if callObj, ok := call.(*jsObject); ok {
			obj.set("functionCall", reorderKeys(callObj, "args", "id", "name"))
		}
	}
	return reorderKeys(obj, "functionCall", "functionResponse", "inlineData", "text", "thought", "thoughtSignature")
}

// googleBody is buildParams plus the @google/genai request mapping.
func googleBody(model *piModel, context []*piMessage, options piStreamOptions, maxTokens int, thinking googleThinking) *jsObject {
	return googleBodyFor(model, context, options, maxTokens, thinking, true)
}

func googleBodyFor(model *piModel, context []*piMessage, options piStreamOptions, maxTokens int, thinking googleThinking, reorderFunctionCall bool) *jsObject {
	body := newJSObject().set("contents", googleSDKContentsFor(googleContents(model, context), reorderFunctionCall))
	if len(context) > 0 && context[0].Role == roleSystem {
		if text := systemMessageText(context[0]); text != "" {
			body.set("systemInstruction", newJSObject().set("parts", []any{newJSObject().set("text", text)}).set("role", "user"))
		}
	}
	var system []*piMessage
	for _, m := range context {
		if m.Role == roleSystem {
			system = append(system, m)
		}
	}
	if tools := getCurrentTools(system); len(tools) > 0 {
		body.set("tools", googleTools(tools))
	}
	generation := newJSObject()
	if options.Temperature != nil {
		generation.set("temperature", *options.Temperature)
	}
	generation.set("maxOutputTokens", float64(maxTokens))
	if thinking.enabled && model.Reasoning {
		config := newJSObject().set("includeThoughts", true)
		if thinking.level != "" {
			config.set("thinkingLevel", thinking.level)
		} else if thinking.budgetTokens != nil {
			config.set("thinkingBudget", *thinking.budgetTokens)
		}
		generation.set("thinkingConfig", config)
	} else if model.Reasoning && !thinking.enabled {
		generation.set("thinkingConfig", disabledGoogleThinkingConfig(model))
	}
	body.set("generationConfig", generation)
	return body
}

// googleSDKError maps a failed request the way @google/genai ApiError
// reports it: the JSON error body (no status prefix).
func googleSDKError(err error) error {
	var failure *httpFailure
	if !errors.As(err, &failure) {
		return err
	}
	status := failure.status
	text := failure.body
	if parsed, parseErr := jsonParse(failure.body); parseErr != nil || failure.body == "" {
		text = jsStringify(newJSObject().set("error", newJSObject().set("message", failure.body).set("code", float64(status)).set("status", http.StatusText(status))))
	} else {
		text = jsStringify(parsed)
	}
	return &providerError{status: &status, message: text, body: text, hasBody: true}
}

func googleStopReason(reason string) (string, error) {
	switch reason {
	case "STOP":
		return "stop", nil
	case "MAX_TOKENS", "CONTINUATION":
		return "length", nil
	case "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "SAFETY", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION", "IMAGE_OTHER", "RECITATION", "FINISH_REASON_UNSPECIFIED", "OTHER", "LANGUAGE", "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS", "NO_IMAGE", "MISSING_THOUGHT_SIGNATURE", "MALFORMED_RESPONSE", "ESCALATION", "PUP_LIMITED_DISABLED", "MODEL_ARMOR":
		return "error", nil
	}
	return "", fmt.Errorf("Unhandled stop reason: %s", reason)
}

func googlePromptBlockError(feedback *jsObject, label string) string {
	reason := "unknown reason"
	if r, _ := strField(feedback, "blockReason"); r != "" {
		reason = r
	}
	details := []string{label + " prompt blocked: " + reason}
	if m, _ := strField(feedback, "blockReasonMessage"); m != "" {
		details = append(details, m)
	}
	ratings, _ := arrField(feedback, "safetyRatings")
	var rendered []string
	for _, rating := range ratings {
		category, _ := strField(rating, "category")
		if category == "" {
			continue
		}
		if p, _ := strField(rating, "probability"); p != "" {
			category += " (" + p + ")"
		}
		rendered = append(rendered, category)
	}
	if len(rendered) > 0 {
		label := "Safety ratings"
		if len(rendered) == 1 {
			label = "Safety rating"
		}
		details = append(details, label+": "+strings.Join(rendered, ", "))
	}
	return strings.Join(details, ". ")
}

// googleWire is the per-protocol half of the Google stream: the api name, the
// prompt-block label (formatGooglePromptBlockError) and the request endpoint
// and auth headers.
type googleWire struct {
	api         string
	promptLabel string
	endpoint    func(model *piModel, options piStreamOptions) (string, error)
	headers     func(model *piModel, options piStreamOptions) (*headerList, error)
	// body overrides the request body builder (Vertex's converter order).
	body func(model *piModel, context []*piMessage, options piStreamOptions, maxTokens int, thinking googleThinking) *jsObject
}

// geminiWire is the google-generative-ai.js request surface.
var geminiWire = googleWire{
	api:         "google-generative-ai",
	promptLabel: "Google",
	endpoint: func(model *piModel, _ piStreamOptions) (string, error) {
		return strings.TrimRight(model.BaseURL, "/") + "/models/" + model.ID + ":streamGenerateContent?alt=sse", nil
	},
	headers: func(model *piModel, options piStreamOptions) (*headerList, error) {
		return newHeaderList().set("Content-Type", "application/json").set("x-goog-api-key", *options.APIKey).
			set("User-Agent", userAgent()).mergeMap(model.Headers).merge(options.Headers), nil
	},
}

func googleStream(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions, maxTokens int, thinking googleThinking) iter.Seq[piEvent] {
	return googleStreamWire(client, model, messages, options, maxTokens, thinking, geminiWire)
}

func googleStreamWire(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions, maxTokens int, thinking googleThinking, wire googleWire) iter.Seq[piEvent] {
	return func(yield func(piEvent) bool) {
		context := collapseSystemMessages(messages)
		output := emptyAssistant(model, "pending")
		output.API = wire.api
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
		if aborted(options.Signal) {
			fail(&piError{message: "Request aborted"})
			return
		}
		headers, err := wire.headers(model, options)
		if err != nil {
			fail(err)
			return
		}
		endpoint, err := wire.endpoint(model, options)
		if err != nil {
			fail(err)
			return
		}
		body := googleBody(model, context, options, maxTokens, thinking)
		if wire.body != nil {
			body = wire.body(model, context, options, maxTokens, thinking)
		}
		response, err := postStream(client, options.Signal, options.TimeoutMs, endpoint, headers, body)
		if err != nil {
			fail(googleSDKError(err))
			return
		}
		defer response.Body.Close()
		push(piEvent{Type: "start"})
		current := -1
		received := 0
		promptBlock := ""
		rawStop := ""
		endCurrent := func() {
			if current < 0 {
				return
			}
			block := output.Content[current]
			if block.Type == piText {
				push(piEvent{Type: "text_end", ContentIndex: current, Content: block.Text})
			} else {
				push(piEvent{Type: "thinking_end", ContentIndex: current, Content: block.Thinking})
			}
		}
		var streamErr error
		readErr := readSSE(response.Body, func(ev sseEvent) bool {
			if stopped {
				return false
			}
			if strings.TrimSpace(ev.data) == "" {
				return true
			}
			chunk, err := jsonParse(ev.data)
			if err != nil {
				streamErr = err
				return false
			}
			if errValue, ok := anyField(chunk, "error"); ok && jsTruthy(errValue) {
				text := jsStringify(chunk)
				pe := &providerError{message: text, body: text, hasBody: true}
				if code, ok := numField(errValue, "code"); ok {
					status := int(code)
					pe.status = &status
				}
				streamErr = pe
				return false
			}
			received++
			if feedback := objField(chunk, "promptFeedback"); feedback != nil && promptBlock == "" {
				if r, _ := anyField(feedback, "blockReason"); jsTruthy(r) {
					promptBlock = googlePromptBlockError(feedback, wire.promptLabel)
				}
			}
			if output.ResponseID == nil || *output.ResponseID == "" {
				if id, _ := strField(chunk, "responseId"); id != "" {
					output.ResponseID = strPtr(id)
				}
			}
			candidates, _ := arrField(chunk, "candidates")
			var candidate any
			if len(candidates) > 0 {
				candidate = candidates[0]
			}
			parts, _ := arrField(objField(candidate, "content"), "parts")
			for _, part := range parts {
				if text, ok := strField(part, "text"); ok {
					thought, _ := anyField(part, "thought")
					isThinking := thought == true
					if current < 0 || (isThinking && output.Content[current].Type != piThinking) || (!isThinking && output.Content[current].Type != piText) {
						endCurrent()
						if isThinking {
							output.Content = append(output.Content, piContent{Type: piThinking})
							current = len(output.Content) - 1
							push(piEvent{Type: "thinking_start", ContentIndex: current})
						} else {
							output.Content = append(output.Content, piContent{Type: piText})
							current = len(output.Content) - 1
							push(piEvent{Type: "text_start", ContentIndex: current})
						}
					}
					block := &output.Content[current]
					sig, _ := strField(part, "thoughtSignature")
					if block.Type == piThinking {
						block.Thinking += text
						if sig != "" {
							block.ThinkingSignature = strPtr(sig)
						}
						push(piEvent{Type: "thinking_delta", ContentIndex: current, Delta: text})
					} else {
						block.Text += text
						if sig != "" {
							block.TextSignature = strPtr(sig)
						}
						push(piEvent{Type: "text_delta", ContentIndex: current, Delta: text})
					}
				}
				if call := objField(part, "functionCall"); call != nil {
					endCurrent()
					current = -1
					name, _ := strField(call, "name")
					provided, _ := strField(call, "id")
					needsNew := provided == ""
					for _, b := range output.Content {
						if b.Type == piToolCall && b.ID == provided {
							needsNew = true
						}
					}
					id := provided
					if needsNew {
						id = fmt.Sprintf("%s_%d_%d", name, time.Now().UnixMilli(), googleToolCallCounter.Add(1))
					}
					args := objField(call, "args")
					if args == nil {
						args = newJSObject()
					}
					block := piContent{Type: piToolCall, ID: id, Name: name, Arguments: args}
					if sig, _ := strField(part, "thoughtSignature"); sig != "" {
						block.ThoughtSignature = strPtr(sig)
					}
					output.Content = append(output.Content, block)
					index := len(output.Content) - 1
					push(piEvent{Type: "toolcall_start", ContentIndex: index, ToolID: id, ToolName: name})
					push(piEvent{Type: "toolcall_delta", ContentIndex: index, Delta: jsStringify(args)})
					call := block
					push(piEvent{Type: "toolcall_end", ContentIndex: index, ToolCall: &call})
				}
			}
			if reason, _ := strField(candidate, "finishReason"); reason != "" {
				rawStop = reason
				mapped, err := googleStopReason(reason)
				if err != nil {
					streamErr = err
					return false
				}
				output.StopReason = mapped
				if mapped == "stop" {
					for _, b := range output.Content {
						if b.Type == piToolCall {
							output.StopReason = "toolUse"
							break
						}
					}
				}
			}
			if usage := objField(chunk, "usageMetadata"); usage != nil {
				cached := int(numOr(usage, "cachedContentTokenCount"))
				output.Usage = piUsage{
					Input:       int(numOr(usage, "promptTokenCount")) - cached,
					Output:      int(numOr(usage, "candidatesTokenCount")) + int(numOr(usage, "thoughtsTokenCount")),
					CacheRead:   cached,
					TotalTokens: int(numOr(usage, "totalTokenCount")),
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
		endCurrent()
		if aborted(options.Signal) {
			fail(&piError{message: "Request was aborted"})
			return
		}
		if output.StopReason == "pending" {
			if promptBlock != "" {
				fail(&piError{message: promptBlock})
				return
			}
			label := "chunks"
			if received == 1 {
				label = "chunk"
			}
			fail(&piError{message: fmt.Sprintf("%s stream ended without a finish reason after receiving %d %s", wire.promptLabel, received, label)})
			return
		}
		if output.StopReason == "error" || output.StopReason == "aborted" {
			message := "An unknown error occurred"
			if rawStop != "" {
				message = "Provider stopped with: " + rawStop
			}
			fail(&piError{message: message})
			return
		}
		push(piEvent{Type: "done", Message: output})
	}
}

// routeProtocols is the set of protocols provider.ts lets a declared route
// name (supportedProtocols).
var routeProtocols = map[string]bool{
	"openai-completions":   true,
	"openai-responses":     true,
	"anthropic-messages":   true,
	"google-generative-ai": true,
}

// piProtocols is the protocol subset this build dispatches (catalog providers
// may speak any of them).
var piProtocols = map[string]func(*http.Client, *piModel, []*piMessage, piStreamOptions) iter.Seq[piEvent]{
	"openai-completions":      streamOpenAICompletions,
	"openai-responses":        streamOpenAIResponses,
	"anthropic-messages":      streamAnthropicMessages,
	"google-generative-ai":    streamGoogleGenerativeAI,
	"pi-messages":             streamPiMessages,
	"azure-openai-responses":  streamAzureOpenAIResponses,
	"google-vertex":           streamGoogleVertex,
	"mistral-conversations":   streamMistralConversations,
	"openai-codex-responses":  streamOpenAICodexResponses,
	"bedrock-converse-stream": streamBedrockConverse,
}
