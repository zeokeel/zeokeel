// Go-only port of pi-ai 1.7.0 api/mistral-conversations.js: the native Mistral
// chat completions endpoint (POST {baseUrl}/v1/chat/completions, SSE chunks in
// Mistral's own message/content-chunk shape). DSH reaches it through
// @earendil-works/pi-ai; no DSH file.

package llmpiai

import (
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"regexp"
	"strings"
)

var mistralIDChars = regexp.MustCompile(`[^a-zA-Z0-9]`)

const (
	// mistralToolCallIDLength is MISTRAL_TOOL_CALL_ID_LENGTH.
	mistralToolCallIDLength = 9
	// mistralMaxErrorBodyChars is MAX_MISTRAL_ERROR_BODY_CHARS.
	mistralMaxErrorBodyChars = 4000
	// mistralHeaderTimeoutMs is the default options.timeoutMs for the request.
	mistralHeaderTimeoutMs = 60000
)

// streamMistralConversations is mistral-conversations.js streamSimple.
func streamMistralConversations(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
	if options.APIKey == nil || *options.APIKey == "" {
		return setupError(model, fmt.Errorf("No API key for provider: %s", model.Provider), options.Signal)
	}
	maxTokens := buildBaseMaxTokens(model, messages, options)
	reasoning := ""
	if options.Reasoning != "" {
		if level := clampThinkingLevel(model, options.Reasoning); level != "off" {
			reasoning = level
		}
	}
	// Models with a thinking level map use reasoning_effort; other reasoning
	// models use prompt_mode.
	effortMap := model.Reasoning && model.ThinkingLevelMap != nil
	reasoningEffort := ""
	promptMode := ""
	if effortMap {
		if reasoning != "" {
			if mapped, ok := model.ThinkingLevelMap[reasoning]; ok && mapped != nil {
				reasoningEffort = *mapped
			} else {
				reasoningEffort = "high"
			}
		} else if off, ok := model.ThinkingLevelMap["off"]; ok && off != nil {
			reasoningEffort = *off
		}
	} else if model.Reasoning && reasoning != "" {
		promptMode = "reasoning"
	}
	opts := responsesOptions{piStreamOptions: options, maxTokens: maxTokens, reasoningEffort: reasoningEffort}
	if promptMode != "" {
		opts.promptMode = promptMode
	}
	return mistralStream(client, model, messages, opts)
}

// mistralStream is mistral-conversations.js stream.
func mistralStream(client *http.Client, model *piModel, context []*piMessage, options responsesOptions) iter.Seq[piEvent] {
	return func(yield func(piEvent) bool) {
		output := emptyAssistant(model, "pending")
		output.API = model.API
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
			message := formatMistralError(err)
			output.ErrorMessage = &message
			push(piEvent{Type: "error", Message: output})
		}
		normalized := resolveTranscript(context, responsesCompatOf(model).supportsMidConvoSystemMessages)
		transformed := transformMessages(normalized, model, func(id string, _ *piModel, _ *piMessage) string {
			return deriveMistralToolCallID(id, 0)
		})
		payload := mistralChatPayload(model, normalized, transformed, options)
		wirePayload := mistralWirePayload(payload)
		endpoint := mistralEndpoint(model)
		headers := mistralHeaders(model, options)
		timeout := options.TimeoutMs
		if timeout == nil {
			ms := float64(mistralHeaderTimeoutMs)
			timeout = &ms
		}
		response, err := postStream(client, options.Signal, timeout, endpoint, headers, wirePayload)
		if err != nil {
			var failure *httpFailure
			if asHTTPFailure(err, &failure) {
				status := failure.status
				fail(&mistralHTTPError{status: status, body: failure.body, statusText: failure.statusText})
				return
			}
			if !aborted(options.Signal) && isTimeoutError(err) {
				fail(&piError{message: fmt.Sprintf("Mistral response headers timed out after %.0fms", *timeout)})
				return
			}
			fail(err)
			return
		}
		defer response.Body.Close()
		push(piEvent{Type: "start"})
		rawStop := ""
		if err := consumeMistralStream(response.Body, model, output, &rawStop, push, func() bool { return stopped }, options); err != nil {
			if stopped {
				return
			}
			fail(err)
			return
		}
		if stopped {
			return
		}
		if aborted(options.Signal) {
			fail(&piError{message: "Request was aborted"})
			return
		}
		if output.StopReason == "pending" {
			fail(&piError{message: "Mistral stream ended without a finish reason"})
			return
		}
		if output.StopReason == "aborted" || output.StopReason == "error" {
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

// mistralHTTPError is MistralHttpError (statusCode + body, no formatting).
type mistralHTTPError struct {
	status     int
	body       string
	statusText string
}

func (e *mistralHTTPError) Error() string {
	if e.statusText != "" {
		return e.statusText
	}
	return fmt.Sprintf("Request failed with status %d", e.status)
}

// formatMistralError is formatMistralError.
func formatMistralError(err error) string {
	var httpErr *mistralHTTPError
	if errors.As(err, &httpErr) {
		status := httpErr.status
		bodyText := strings.TrimSpace(httpErr.body)
		if bodyText != "" {
			return fmt.Sprintf("Mistral API error (%d): %s", status, truncateErrorText(bodyText, mistralMaxErrorBodyChars))
		}
		return fmt.Sprintf("Mistral API error (%d): %s", status, httpErr.Error())
	}
	return err.Error()
}

func isTimeoutError(err error) bool {
	var connection *connectionError
	if !errors.As(err, &connection) {
		return false
	}
	return connection.message == "Request timed out."
}

// mistralEndpoint is requestMistralStream's URL: baseUrl's path plus
// v1/chat/completions.
func mistralEndpoint(model *piModel) string {
	base, err := parseURL(model.BaseURL)
	if err != nil {
		return strings.TrimRight(model.BaseURL, "/") + "/v1/chat/completions"
	}
	path := strings.TrimRight(base.Path, "/")
	return base.Scheme + "://" + base.Host + path + "/v1/chat/completions"
}

// mistralHeaders is buildMistralHeaders.
func mistralHeaders(model *piModel, options responsesOptions) *headerList {
	headers := newHeaderList().
		set("accept", "text/event-stream").
		set("authorization", "Bearer "+*options.APIKey).
		set("content-type", "application/json")
	headers.mergeMap(model.Headers)
	headers.merge(options.Headers)
	if mistralUsesPromptCaching(options) {
		modelAffinity := mistralHeaderOverride(model.Headers, "x-affinity")
		_, optionAffinity := headerListHas(options.Headers, "x-affinity")
		if !modelAffinity && !optionAffinity {
			headers.set("x-affinity", options.SessionID)
		}
	}
	return headers
}

func headerListHas(list *headerList, name string) (string, bool) {
	if list == nil {
		return "", false
	}
	return list.get(name)
}

func mistralHeaderOverride(headers map[string]string, target string) bool {
	for name := range headers {
		if strings.ToLower(name) == target {
			return true
		}
	}
	return false
}

func mistralUsesPromptCaching(options responsesOptions) bool {
	return options.CacheRetention != "none" && options.SessionID != ""
}

// mistralChatPayload is buildChatPayload (before the wire rename).
func mistralChatPayload(model *piModel, context, transformed []*piMessage, options responsesOptions) *jsObject {
	payload := newJSObject().set("model", model.ID).set("stream", true).
		set("messages", mistralMessages(transformed, model.hasInput("image")))
	tools := getCurrentTools(context)
	if len(tools) > 0 {
		payload.set("tools", mistralTools(tools))
	}
	if options.Temperature != nil {
		payload.set("temperature", *options.Temperature)
	}
	if options.maxTokens > 0 {
		payload.set("maxTokens", float64(options.maxTokens))
	}
	if options.promptMode != "" {
		payload.set("promptMode", options.promptMode)
	}
	if options.reasoningEffort != "" {
		payload.set("reasoningEffort", options.reasoningEffort)
	}
	if mistralUsesPromptCaching(options) {
		payload.set("promptCacheKey", options.SessionID)
	}
	return payload
}

// mistralWirePayload is toMistralWirePayload: camelCase members become the
// snake_case names Mistral reads, re-appended in the remap table's order.
func mistralWirePayload(payload *jsObject) *jsObject {
	wire := payload
	for _, pair := range [][2]string{
		{"topP", "top_p"},
		{"maxTokens", "max_tokens"},
		{"randomSeed", "random_seed"},
		{"responseFormat", "response_format"},
		{"toolChoice", "tool_choice"},
		{"presencePenalty", "presence_penalty"},
		{"frequencyPenalty", "frequency_penalty"},
		{"parallelToolCalls", "parallel_tool_calls"},
		{"reasoningEffort", "reasoning_effort"},
		{"promptMode", "prompt_mode"},
		{"promptCacheKey", "prompt_cache_key"},
		{"safePrompt", "safe_prompt"},
	} {
		if value, ok := wire.get(pair[0]); ok {
			wire.set(pair[1], value)
			wire.delete(pair[0])
		}
	}
	messages, _ := arrField(wire, "messages")
	converted := make([]any, len(messages))
	for i, message := range messages {
		converted[i] = mistralWireMessage(message)
	}
	wire.set("messages", converted)
	return wire
}

// mistralWireMessage is toMistralWireMessage.
func mistralWireMessage(message any) any {
	obj, ok := message.(*jsObject)
	if !ok {
		return message
	}
	if value, ok := obj.get("toolCalls"); ok {
		obj.set("tool_calls", value)
		obj.delete("toolCalls")
	}
	if value, ok := obj.get("toolCallId"); ok {
		obj.set("tool_call_id", value)
		obj.delete("toolCallId")
	}
	if chunks, ok := arrField(obj, "content"); ok {
		converted := make([]any, len(chunks))
		for i, chunk := range chunks {
			converted[i] = mistralWireContentChunk(chunk)
		}
		obj.set("content", converted)
	}
	return obj
}

// mistralWireContentChunk is toMistralWireContentChunk.
func mistralWireContentChunk(chunk any) any {
	obj, ok := chunk.(*jsObject)
	if !ok {
		return chunk
	}
	for _, pair := range [][2]string{
		{"imageUrl", "image_url"},
		{"documentUrl", "document_url"},
		{"documentName", "document_name"},
		{"fileId", "file_id"},
		{"referenceIds", "reference_ids"},
		{"inputAudio", "input_audio"},
	} {
		if value, ok := obj.get(pair[0]); ok {
			obj.set(pair[1], value)
			obj.delete(pair[0])
		}
	}
	return obj
}

// mistralMessages is toChatMessages.
func mistralMessages(messages []*piMessage, supportsImages bool) []any {
	result := make([]any, 0, len(messages))
	for index, msg := range messages {
		switch msg.Role {
		case roleSystem:
			// A later system message is rendered the same way: this build's
			// messages carry no named sections (like the completions port).
			_ = index
			text := systemMessageText(msg)
			if text != "" {
				result = append(result, newJSObject().set("role", "system").set("content", sanitizeSurrogates(text)))
			}
		case roleUser:
			if msg.UserText != nil {
				result = append(result, newJSObject().set("role", "user").set("content", sanitizeSurrogates(*msg.UserText)))
				continue
			}
			hadImages := false
			content := make([]any, 0, len(msg.Content))
			for _, item := range msg.Content {
				if item.Type == piImage {
					hadImages = true
				}
				if item.Type != piText && !supportsImages {
					continue
				}
				if item.Type == piText {
					content = append(content, newJSObject().set("type", "text").set("text", sanitizeSurrogates(item.Text)))
				} else {
					content = append(content, newJSObject().set("type", "image_url").set("imageUrl", "data:"+item.MimeType+";base64,"+item.Data))
				}
			}
			if len(content) > 0 {
				result = append(result, newJSObject().set("role", "user").set("content", content))
				continue
			}
			if hadImages && !supportsImages {
				result = append(result, newJSObject().set("role", "user").set("content", "(image omitted: model does not support images)"))
			}
		case roleAssistant:
			contentParts := []any{}
			toolCalls := []any{}
			for _, block := range msg.Content {
				if block.Type == piText {
					if strings.TrimSpace(block.Text) != "" {
						contentParts = append(contentParts, newJSObject().set("type", "text").set("text", sanitizeSurrogates(block.Text)))
					}
					continue
				}
				if block.Type == piThinking {
					if strings.TrimSpace(block.Thinking) != "" {
						contentParts = append(contentParts, newJSObject().set("type", "thinking").
							set("thinking", []any{newJSObject().set("type", "text").set("text", sanitizeSurrogates(block.Thinking))}))
					}
					continue
				}
				arguments := block.Arguments
				if arguments == nil {
					arguments = newJSObject()
				}
				toolCalls = append(toolCalls, newJSObject().set("id", block.ID).set("type", "function").
					set("function", newJSObject().set("name", block.Name).set("arguments", jsStringify(arguments))).
					set("index", float64(0)))
			}
			assistant := newJSObject().set("role", "assistant").set("prefix", false)
			if len(contentParts) > 0 {
				assistant.set("content", contentParts)
			}
			if len(toolCalls) > 0 {
				assistant.set("toolCalls", toolCalls)
			}
			if len(contentParts) > 0 || len(toolCalls) > 0 {
				result = append(result, assistant)
			}
		case roleToolResult:
			textParts := make([]string, 0, len(msg.Content))
			hasImages := false
			for _, part := range msg.Content {
				if part.Type == piImage {
					hasImages = true
				}
				if part.Type == piText {
					textParts = append(textParts, sanitizeSurrogates(part.Text))
				}
			}
			toolContent := []any{newJSObject().set("type", "text").set("text", mistralToolResultText(strings.Join(textParts, "\n"), hasImages, supportsImages, msg.IsError))}
			for _, part := range msg.Content {
				if !supportsImages || part.Type != piImage {
					continue
				}
				toolContent = append(toolContent, newJSObject().set("type", "image_url").set("imageUrl", "data:"+part.MimeType+";base64,"+part.Data))
			}
			result = append(result, newJSObject().set("role", "tool").set("toolCallId", msg.ToolCallID).
				set("name", msg.ToolName).set("content", toolContent))
		}
	}
	return result
}

// mistralToolResultText is buildToolResultText.
func mistralToolResultText(text string, hasImages, supportsImages, isError bool) string {
	trimmed := strings.TrimSpace(text)
	errorPrefix := ""
	if isError {
		errorPrefix = "[tool error] "
	}
	if trimmed != "" {
		imageSuffix := ""
		if hasImages && !supportsImages {
			imageSuffix = "\n[tool image omitted: model does not support images]"
		}
		return errorPrefix + trimmed + imageSuffix
	}
	if hasImages {
		if supportsImages {
			if isError {
				return "[tool error] (see attached image)"
			}
			return "(see attached image)"
		}
		if isError {
			return "[tool error] (image omitted: model does not support images)"
		}
		return "(image omitted: model does not support images)"
	}
	if isError {
		return "[tool error] (no tool output)"
	}
	return "(no tool output)"
}

// mistralTools is toFunctionTools (strict stays false: the Go build has no
// constrained-sampling configuration).
func mistralTools(tools []piTool) []any {
	out := make([]any, len(tools))
	for i, tool := range tools {
		params, err := jsParse(tool.Parameters)
		if err != nil {
			params = undefinedValue{}
		}
		out[i] = newJSObject().set("type", "function").set("function",
			newJSObject().set("name", tool.Name).set("description", tool.Description).
				set("parameters", params).set("strict", false))
	}
	return out
}

// deriveMistralToolCallID is deriveMistralToolCallId.
func deriveMistralToolCallID(id string, attempt int) string {
	normalized := mistralIDChars.ReplaceAllString(id, "")
	if attempt == 0 && len(normalized) == mistralToolCallIDLength {
		return normalized
	}
	seedBase := normalized
	if seedBase == "" {
		seedBase = id
	}
	seed := seedBase
	if attempt != 0 {
		seed = fmt.Sprintf("%s:%d", seedBase, attempt)
	}
	hashed := mistralIDChars.ReplaceAllString(shortHash(seed), "")
	if len(hashed) > mistralToolCallIDLength {
		hashed = hashed[:mistralToolCallIDLength]
	}
	return hashed
}

// mistralOpenCall is the stream state of one Mistral tool call.
type mistralOpenCall struct {
	contentIndex int
	arguments    *toolCallArgumentText
}

// consumeMistralStream is consumeChatStream.
func consumeMistralStream(body io.Reader, model *piModel, output *piMessage, rawStop *string, push func(piEvent), stopped func() bool, options responsesOptions) error {
	currentBlock := -1
	blockIndex := func() int { return len(output.Content) - 1 }
	finishCurrentBlock := func() {
		if currentBlock < 0 {
			return
		}
		block := output.Content[currentBlock]
		if block.Type == piText {
			push(piEvent{Type: "text_end", ContentIndex: blockIndex(), Content: block.Text})
		} else if block.Type == piThinking {
			push(piEvent{Type: "thinking_end", ContentIndex: blockIndex(), Content: block.Thinking})
		}
	}
	openCalls := map[int]*mistralOpenCall{}
	openOrder := []int{}
	var streamErr error
	readErr := readSSE(body, func(sse sseEvent) bool {
		if stopped() {
			return false
		}
		data := strings.TrimSpace(sse.data)
		if data == "" {
			return true
		}
		if data == "[DONE]" {
			return false
		}
		parsed, err := jsonParse(data)
		if err != nil {
			streamErr = err
			return false
		}
		chunk, ok := parsed.(*jsObject)
		if !ok {
			streamErr = fmt.Errorf("Invalid Mistral streaming event")
			return false
		}
		if _, ok := arrField(chunk, "choices"); !ok {
			streamErr = fmt.Errorf("Invalid Mistral streaming event")
			return false
		}
		if output.ResponseID == nil {
			if id, _ := strField(chunk, "id"); id != "" {
				output.ResponseID = strPtr(id)
			}
		}
		if usage := objField(chunk, "usage"); usage != nil {
			promptTokens := int(numOr(usage, "prompt_tokens"))
			cached := mistralCachedPromptTokens(usage, promptTokens)
			output.Usage.Input = max(0, promptTokens-cached)
			output.Usage.Output = int(numOr(usage, "completion_tokens"))
			output.Usage.CacheRead = cached
			output.Usage.CacheWrite = 0
			total := int(numOr(usage, "total_tokens"))
			if total == 0 {
				total = output.Usage.Input + output.Usage.Output + output.Usage.CacheRead + output.Usage.CacheWrite
			}
			output.Usage.TotalTokens = total
		}
		choices, _ := arrField(chunk, "choices")
		if len(choices) == 0 {
			return true
		}
		choice, _ := choices[0].(*jsObject)
		if choice == nil {
			return true
		}
		if reason, ok := choice.get("finish_reason"); ok {
			*rawStop, _ = reason.(string)
			stopReason, errorMessage := mistralStopReason(reason)
			output.StopReason = stopReason
			if errorMessage != "" {
				output.ErrorMessage = &errorMessage
			} else {
				output.ErrorMessage = nil
			}
		}
		delta := objField(choice, "delta")
		if delta == nil {
			return true
		}
		if content, ok := delta.get("content"); ok && content != nil && !isUndefined(content) {
			switch value := content.(type) {
			case string:
				mistralTextDelta(output, &currentBlock, value, push, finishCurrentBlock)
			case []any:
				for _, item := range value {
					if text, ok := item.(string); ok {
						mistralTextDelta(output, &currentBlock, text, push, finishCurrentBlock)
						continue
					}
					itemObj, ok := item.(*jsObject)
					if !ok {
						continue
					}
					kind, _ := strField(itemObj, "type")
					if kind == "thinking" {
						parts, _ := arrField(itemObj, "thinking")
						var b strings.Builder
						for _, part := range parts {
							text, _ := strField(part, "text")
							b.WriteString(text)
						}
						mistralThinkingDelta(output, &currentBlock, b.String(), push, finishCurrentBlock)
					} else if kind == "text" {
						text, _ := strField(itemObj, "text")
						mistralTextDelta(output, &currentBlock, text, push, finishCurrentBlock)
					}
				}
			}
		}
		toolCalls, _ := arrField(delta, "tool_calls")
		for _, entry := range toolCalls {
			toolCall, _ := entry.(*jsObject)
			if toolCall == nil {
				continue
			}
			if currentBlock >= 0 {
				finishCurrentBlock()
				currentBlock = -1
			}
			rawID, _ := strField(toolCall, "id")
			var callID string
			if rawID != "" && rawID != "null" {
				callID = rawID
			} else {
				callID = deriveMistralToolCallID(fmt.Sprintf("toolcall:%d", int(numOr(toolCall, "index"))), 0)
			}
			key := int(numOr(toolCall, "index"))
			if _, ok := toolCall.get("index"); !ok {
				key = len(output.Content)
			}
			fn := objField(toolCall, "function")
			open := openCalls[key]
			if open == nil {
				name := ""
				if fn != nil {
					name, _ = strField(fn, "name")
				}
				output.Content = append(output.Content, piContent{Type: piToolCall, ID: callID, Name: name, Arguments: newJSObject()})
				open = &mistralOpenCall{contentIndex: len(output.Content) - 1, arguments: &toolCallArgumentText{}}
				openCalls[key] = open
				openOrder = append(openOrder, key)
				push(piEvent{Type: "toolcall_start", ContentIndex: open.contentIndex, ToolID: callID, ToolName: name})
			}
			argsDelta := ""
			if fn != nil {
				if text, ok := fn.get("arguments"); ok {
					if stringArgs, isString := text.(string); isString {
						argsDelta = stringArgs
					} else if text != nil && !isUndefined(text) {
						argsDelta = jsStringify(text)
					}
				}
			}
			output.Content[open.contentIndex].Arguments = open.arguments.append(argsDelta)
			push(piEvent{Type: "toolcall_delta", ContentIndex: open.contentIndex, Delta: argsDelta})
		}
		return true
	})
	if readErr != nil {
		return readErr
	}
	if streamErr != nil {
		return streamErr
	}
	finishCurrentBlock()
	for _, key := range openOrder {
		open := openCalls[key]
		args, argsErr := open.arguments.finish()
		block := &output.Content[open.contentIndex]
		block.Arguments, block.ArgumentsError = args, argsErr
		call := *block
		push(piEvent{Type: "toolcall_end", ContentIndex: open.contentIndex, ToolCall: &call})
	}
	return nil
}

func mistralCachedPromptTokens(usage *jsObject, promptTokens int) int {
	cached := 0
	for _, path := range [][2]string{
		{"promptTokensDetails", "cachedTokens"},
		{"prompt_tokens_details", "cached_tokens"},
		{"promptTokenDetails", "cachedTokens"},
		{"prompt_token_details", "cached_tokens"},
	} {
		if details := objField(usage, path[0]); details != nil {
			if value, ok := numField(details, path[1]); ok {
				cached = int(value)
				break
			}
		}
	}
	if cached == 0 {
		for _, name := range []string{"numCachedTokens", "num_cached_tokens"} {
			if value, ok := numField(usage, name); ok {
				cached = int(value)
				break
			}
		}
	}
	if cached < 0 {
		cached = 0
	}
	return min(promptTokens, cached)
}

func mistralStopReason(reason any) (string, string) {
	if reason == nil {
		return "stop", ""
	}
	text, _ := reason.(string)
	switch text {
	case "stop":
		return "stop", ""
	case "length", "model_length":
		return "length", ""
	case "tool_calls":
		return "toolUse", ""
	}
	return "error", "Provider stopped with: " + text
}

func mistralTextDelta(output *piMessage, currentBlock *int, text string, push func(piEvent), finish func()) {
	delta := sanitizeSurrogates(text)
	if delta == "" {
		return
	}
	if *currentBlock < 0 || output.Content[*currentBlock].Type != piText {
		finish()
		output.Content = append(output.Content, piContent{Type: piText})
		*currentBlock = len(output.Content) - 1
		push(piEvent{Type: "text_start", ContentIndex: *currentBlock})
	}
	output.Content[*currentBlock].Text += delta
	push(piEvent{Type: "text_delta", ContentIndex: *currentBlock, Delta: delta})
}

func mistralThinkingDelta(output *piMessage, currentBlock *int, text string, push func(piEvent), finish func()) {
	delta := sanitizeSurrogates(text)
	if delta == "" {
		return
	}
	if *currentBlock < 0 || output.Content[*currentBlock].Type != piThinking {
		finish()
		output.Content = append(output.Content, piContent{Type: piThinking})
		*currentBlock = len(output.Content) - 1
		push(piEvent{Type: "thinking_start", ContentIndex: *currentBlock})
	}
	output.Content[*currentBlock].Thinking += delta
	push(piEvent{Type: "thinking_delta", ContentIndex: *currentBlock, Delta: delta})
}
