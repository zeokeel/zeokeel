// Go-only port of pi-ai 1.7.0 api/pi-messages.js: pi's own message protocol,
// a single POST of { model, context, options } to <baseUrl>/messages whose
// response is an SSE stream of serialized assistant-message events plus a
// terminal done/error event. DSH reaches it through @earendil-works/pi-ai; no
// DSH file.

package llmpiai

import (
	"context"
	"fmt"
	"iter"
	"net/http"
	"strings"
)

// piMessagesResponseError is pi-ai's PiMessagesResponseError.
type piMessagesResponseError struct {
	message  string
	code     string
	status   int
	statusTx string
}

func (e *piMessagesResponseError) Error() string { return e.message }

func parsePiMessagesErrorBody(body string) *jsObject {
	parsed, err := jsonParse(body)
	if err != nil {
		return nil
	}
	obj, ok := parsed.(*jsObject)
	if !ok || obj == nil {
		return nil
	}
	errorField, ok := obj.get("error")
	if !ok {
		return nil
	}
	if errorObj, ok := errorField.(*jsObject); ok && errorObj != nil {
		return obj
	}
	return nil
}

func formatPiMessagesResponseError(status int, statusText, body string, errorBody *jsObject) string {
	message := ""
	code := ""
	if errorBody != nil {
		inner := objField(errorBody, "error")
		if text, ok := strField(inner, "message"); ok {
			message = text
		}
		if text, ok := strField(inner, "code"); ok {
			code = text
		}
	}
	suffix := body
	if errorBody != nil && message != "" {
		suffix = message
	}
	codeSuffix := ""
	if code != "" {
		codeSuffix = " (" + code + ")"
	}
	return fmt.Sprintf("%d %s: %s%s", status, statusText, suffix, codeSuffix)
}

func createPiMessagesResponseError(body string, status int, statusText string) *piMessagesResponseError {
	errorBody := parsePiMessagesErrorBody(body)
	code := ""
	if errorBody != nil {
		if text, ok := strField(objField(errorBody, "error"), "code"); ok {
			code = text
		}
	}
	return &piMessagesResponseError{
		message:  formatPiMessagesResponseError(status, statusText, body, errorBody),
		code:     code,
		status:   status,
		statusTx: statusText,
	}
}

// streamPiMessages is pi-messages.js streamSimple.
func streamPiMessages(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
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
			message := err.Error()
			output.ErrorMessage = &message
			push(piEvent{Type: "error", Message: output})
		}
		if options.APIKey == nil || *options.APIKey == "" {
			fail(fmt.Errorf("No API key provided for provider %q", model.Provider))
			return
		}
		endpoint := strings.TrimRight(model.BaseURL, "/") + "/messages"
		payload := newJSObject().set("model", model.ID)
		context := newJSObject()
		blockMessages := make([]any, len(messages))
		for i, message := range messages {
			blockMessages[i] = message.toJS()
		}
		context.set("messages", blockMessages)
		payload.set("context", context)
		payloadOptions := newJSObject()
		payloadOptions.set("temperature", optionalFloat(options.Temperature))
		payloadOptions.set("maxTokens", optionalInt(options.MaxTokens))
		payloadOptions.set("reasoning", jsOptionalString(options.Reasoning))
		payloadOptions.set("cacheRetention", jsOptionalString(piMessagesCacheRetention(options.CacheRetention, options.Env)))
		payloadOptions.set("sessionId", jsOptionalString(options.SessionID))
		payload.set("options", payloadOptions)
		headers := newHeaderList().
			set("authorization", "Bearer "+*options.APIKey).
			set("accept", "text/event-stream").
			set("content-type", "application/json").
			mergeMap(model.Headers).merge(options.Headers)
		response, err := postStream(client, options.Signal, options.TimeoutMs, endpoint, headers, payload)
		if err != nil {
			var failure *httpFailure
			if asHTTPFailure(err, &failure) {
				fail(createPiMessagesResponseError(failure.body, failure.status, failure.statusText))
				return
			}
			fail(piMessagesTransportError(err, options.Signal))
			return
		}
		defer response.Body.Close()
		toolArguments := map[int]*toolCallArgumentText{}
		terminal := false
		readErr := readSSE(response.Body, func(sse sseEvent) bool {
			if stopped {
				return false
			}
			text := strings.TrimSpace(sse.data)
			if text == "" || text == "[DONE]" {
				return true
			}
			event, err := jsonParse(text)
			if err != nil {
				stopped = true
				return false
			}
			obj, _ := event.(*jsObject)
			if obj == nil {
				return true
			}
			ev, convertErr := convertPiMessagesEvent(output, obj, toolArguments)
			if convertErr != nil {
				// pi-ai throws out of the async loop; the catch below reports it.
				stopped = true
				return false
			}
			push(ev)
			if ev.Type == "done" || ev.Type == "error" {
				terminal = true
				return false
			}
			return true
		})
		if stopped || terminal {
			return
		}
		if readErr != nil {
			fail(piMessagesTransportError(readErr, options.Signal))
			return
		}
		fail(fmt.Errorf("%s stream ended without a terminal event", model.Provider))
	}
}

// piMessagesCacheRetention is resolveCacheRetention in pi-messages.js.
func piMessagesCacheRetention(cacheRetention string, env map[string]string) string {
	if cacheRetention != "" {
		return cacheRetention
	}
	if providerEnv("PI_CACHE_RETENTION", env) == "long" {
		return "long"
	}
	return ""
}

// convertPiMessagesEvent is createEventConverter.
func convertPiMessagesEvent(partial *piMessage, event *jsObject, toolArguments map[int]*toolCallArgumentText) (piEvent, error) {
	eventType, _ := strField(event, "type")
	if rawIndex, ok := event.get("contentIndex"); ok && rawIndex != nil && !isUndefined(rawIndex) {
		index, isNumber := rawIndex.(float64)
		limit := len(partial.Content) - 1
		if strings.HasSuffix(eventType, "_start") {
			limit = len(partial.Content)
		}
		if !isNumber || index < 0 || index > float64(limit) || index != float64(int(index)) {
			return piEvent{}, fmt.Errorf("Invalid contentIndex %s in pi-messages %s event", jsStringify(rawIndex), eventType)
		}
	}
	contentIndex := int(numOr(event, "contentIndex"))
	switch eventType {
	case "done":
		partial.StopReason, _ = strField(event, "reason")
		if usage := objField(event, "usage"); usage != nil {
			partial.Usage = decodeWireUsage(usage)
		}
		partial.ResponseID = nilIfEmpty(providerString(event, "responseId"))
		partial.ResponseModel = nilIfEmpty(providerString(event, "responseModel"))
		partial.ProviderThinkingLevel = nilIfEmpty(providerString(event, "providerThinkingLevel"))
		return piEvent{Type: "done", Message: partial}, nil
	case "error":
		partial.StopReason, _ = strField(event, "reason")
		if usage := objField(event, "usage"); usage != nil {
			partial.Usage = decodeWireUsage(usage)
		}
		partial.ErrorMessage = nilIfEmpty(providerString(event, "errorMessage"))
		partial.ResponseID = nilIfEmpty(providerString(event, "responseId"))
		partial.ResponseModel = nilIfEmpty(providerString(event, "responseModel"))
		partial.ProviderThinkingLevel = nilIfEmpty(providerString(event, "providerThinkingLevel"))
		return piEvent{Type: "error", Message: partial}, nil
	case "start":
		return piEvent{Type: "start"}, nil
	case "text_start":
		partial.Content = setContentAt(partial.Content, contentIndex, piContent{Type: piText})
		return piEvent{Type: "text_start", ContentIndex: contentIndex}, nil
	case "text_delta":
		delta, _ := strField(event, "delta")
		if contentIndex < len(partial.Content) {
			partial.Content[contentIndex].Text += delta
		}
		return piEvent{Type: "text_delta", ContentIndex: contentIndex, Delta: delta}, nil
	case "text_end":
		if contentIndex < len(partial.Content) {
			text, _ := strField(event, "content")
			partial.Content[contentIndex].Text = text
			partial.Content[contentIndex].TextSignature = nilIfEmpty(providerString(event, "contentSignature"))
		}
		content, _ := strField(event, "content")
		return piEvent{Type: "text_end", ContentIndex: contentIndex, Content: content}, nil
	case "thinking_start":
		partial.Content = setContentAt(partial.Content, contentIndex, piContent{Type: piThinking})
		return piEvent{Type: "thinking_start", ContentIndex: contentIndex}, nil
	case "thinking_delta":
		delta, _ := strField(event, "delta")
		if contentIndex < len(partial.Content) {
			partial.Content[contentIndex].Thinking += delta
		}
		return piEvent{Type: "thinking_delta", ContentIndex: contentIndex, Delta: delta}, nil
	case "thinking_end":
		if contentIndex < len(partial.Content) {
			content, _ := strField(event, "content")
			partial.Content[contentIndex].Thinking = content
			partial.Content[contentIndex].ThinkingSignature = nilIfEmpty(providerString(event, "contentSignature"))
			if redacted, ok := event.get("redacted"); ok {
				if flag, isBool := redacted.(bool); isBool {
					partial.Content[contentIndex].Redacted = boolPtr(flag)
				}
			}
		}
		content, _ := strField(event, "content")
		return piEvent{Type: "thinking_end", ContentIndex: contentIndex, Content: content}, nil
	case "toolcall_start":
		id, _ := strField(event, "id")
		name, _ := strField(event, "toolName")
		partial.Content = setContentAt(partial.Content, contentIndex, piContent{Type: piToolCall, ID: id, Name: name, Arguments: newJSObject()})
		toolArguments[contentIndex] = &toolCallArgumentText{}
		return piEvent{Type: "toolcall_start", ContentIndex: contentIndex, ToolID: id, ToolName: name}, nil
	case "toolcall_delta":
		delta, _ := strField(event, "delta")
		if stream := toolArguments[contentIndex]; stream != nil && contentIndex < len(partial.Content) {
			partial.Content[contentIndex].Arguments = stream.append(delta)
		}
		return piEvent{Type: "toolcall_delta", ContentIndex: contentIndex, Delta: delta}, nil
	case "toolcall_end":
		if contentIndex < len(partial.Content) {
			if call := objField(event, "toolCall"); call != nil {
				applyPiContent(partial, contentIndex, call)
			}
		}
		delete(toolArguments, contentIndex)
		if contentIndex < len(partial.Content) {
			call := partial.Content[contentIndex]
			return piEvent{Type: "toolcall_end", ContentIndex: contentIndex, ToolCall: &call}, nil
		}
		return piEvent{Type: "toolcall_end", ContentIndex: contentIndex}, nil
	}
	return piEvent{Type: eventType, ContentIndex: contentIndex}, nil
}

func setContentAt(content []piContent, index int, block piContent) []piContent {
	for len(content) <= index {
		content = append(content, piContent{})
	}
	content[index] = block
	return content
}

// applyPiContent copies a serialized tool-call content block onto the block.
func applyPiContent(message *piMessage, index int, call *jsObject) {
	if index >= len(message.Content) {
		return
	}
	block := &message.Content[index]
	if id, ok := strField(call, "id"); ok {
		block.ID = id
	}
	if name, ok := strField(call, "name"); ok {
		block.Name = name
	}
	if kind, ok := strField(call, "type"); ok && kind != "" {
		block.Type = kind
	}
	if arguments, ok := call.get("arguments"); ok {
		if obj, isObj := arguments.(*jsObject); isObj {
			block.Arguments = obj
		}
	}
	if signature, ok := strField(call, "thoughtSignature"); ok {
		block.ThoughtSignature = strPtr(signature)
	}
}

// piMessagesTransportError maps a transport failure the way pi-ai reports it:
// pi-messages only formats its own response errors, so a transport failure
// keeps its message.
func piMessagesTransportError(err error, signal context.Context) error {
	if aborted(signal) {
		return &piError{message: "Request was aborted"}
	}
	return err
}
