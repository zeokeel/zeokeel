// Go-only port of pi-ai 1.7.0 api/bedrock-converse-stream.js: AWS Bedrock's
// ConverseStream API — the restJson request body, SigV4 (or bearer-token)
// authentication and the binary application/vnd.amazon.eventstream response.
// DSH reaches it through @earendil-works/pi-ai; no DSH file.

package llmpiai

import (
	"encoding/base64"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"regexp"
	"strings"
)

const (
	bedrockEmptyTextPlaceholder = "<empty>"
	// bedrockRedactedThinkingPlaceholder matches the Anthropic path.
	bedrockRedactedThinkingPlaceholder = "[Reasoning redacted]"
)

// bedrockErrorPrefixes is BEDROCK_ERROR_PREFIXES.
var bedrockErrorPrefixes = map[string]string{
	"InternalServerException":     "Internal server error",
	"ModelStreamErrorException":   "Model stream error",
	"ValidationException":         "Validation error",
	"ThrottlingException":         "Throttling error",
	"ServiceUnavailableException": "Service unavailable",
}

// streamBedrockConverse is bedrock-converse-stream.js streamSimple.
func streamBedrockConverse(client *http.Client, model *piModel, messages []*piMessage, options piStreamOptions) iter.Seq[piEvent] {
	maxTokens := buildBaseMaxTokens(model, messages, options)
	if options.Reasoning != "" && bedrockIsAnthropicClaude(model) {
		if !bedrockSupportsAdaptiveThinking(model) {
			baseMaxTokens := maxTokens
			adjustedMaxTokens, thinkingBudget := adjustMaxTokensForThinking(&baseMaxTokens, model.MaxTokens, options.Reasoning, options.ThinkingBudgets)
			maxTokens = clampMaxTokensToContext(model, messages, adjustedMaxTokens)
			budgets := map[string]float64{}
			for name, value := range options.ThinkingBudgets {
				budgets[name] = value
			}
			budgets[clampReasoning(options.Reasoning)] = mathMin(thinkingBudget, float64(max(0, maxTokens-1024)))
			options.ThinkingBudgets = budgets
		}
	}
	return bedrockStream(client, model, messages, options, maxTokens)
}

func mathMin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// bedrockStream is bedrock-converse-stream.js stream.
func bedrockStream(client *http.Client, model *piModel, context []*piMessage, options piStreamOptions, inferenceMaxTokens int) iter.Seq[piEvent] {
	return func(yield func(piEvent) bool) {
		normalized := collapseSystemMessages(context)
		output := emptyAssistant(model, "pending")
		output.API = "bedrock-converse-stream"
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
			message := formatBedrockError(err)
			output.ErrorMessage = &message
			push(piEvent{Type: "error", Message: output})
		}
		creds, err := resolveBedrockCredentials(client, options)
		if err != nil {
			fail(err)
			return
		}
		endpoint, err := bedrockEndpoint(model, options)
		if err != nil {
			fail(err)
			return
		}
		cacheRetention := resolveBedrockCacheRetention(options.CacheRetention, options.Env)
		body, err := bedrockRequestBody(model, normalized, options, cacheRetention, inferenceMaxTokens)
		if err != nil {
			fail(err)
			return
		}
		escapedPath := "/model/" + bedrockEscapeModelID(model.ID) + "/converse-stream"
		payload := []byte(jsStringify(body))
		headers := newHeaderList().set("content-type", "application/json").mergeMap(model.Headers).merge(options.Headers)
		if creds.bearer != "" {
			headers.set("Authorization", "Bearer "+creds.bearer)
		}
		// The model id stays percent-encoded on the wire (Smithy serializes it
		// with encodeURIComponent), so the request carries an explicit RawPath.
		base, parseErr := parseURL(endpoint)
		if parseErr != nil {
			fail(&connectionError{message: "Connection error.", cause: parseErr})
			return
		}
		decodedPath, unescapeErr := urlPathUnescape(escapedPath)
		if unescapeErr != nil {
			decodedPath = escapedPath
		}
		requestURL := *base
		requestURL.Path = decodedPath
		requestURL.RawPath = escapedPath
		request, err := http.NewRequest(http.MethodPost, requestURL.String(), strings.NewReader(string(payload)))
		if err != nil {
			fail(&connectionError{message: "Connection error.", cause: err})
			return
		}
		request.URL.RawPath = escapedPath
		headers.apply(request.Header)
		if creds.bearer == "" {
			// The SDK signs the host (":authority" over HTTP/2).
			request.Host = request.URL.Host
			signBedrockRequest(request, creds, payload, bedrockRegion(model, options))
		}
		httpResponse, err := client.Do(request.WithContext(contextOrBackground(options.Signal)))
		if err != nil {
			if aborted(options.Signal) {
				fail(&piError{message: "Request was aborted"})
				return
			}
			fail(&connectionError{message: "Connection error.", cause: err})
			return
		}
		defer httpResponse.Body.Close()
		if httpResponse.StatusCode < 200 || httpResponse.StatusCode >= 300 {
			raw := readAllString(httpResponse.Body)
			fail(bedrockHTTPError(httpResponse, raw))
			return
		}
		push(piEvent{Type: "start"})
		openBlocks := map[int]*bedrockOpenBlock{}
		blockOrder := []int{}
		var rawStop string
		var streamErr error
		readErr := readBedrockEventStream(httpResponse.Body, func(frame bedrockFrame) bool {
			if stopped {
				return false
			}
			if frame.exceptionType != "" {
				streamErr = &piError{message: string(frame.payload)}
				return false
			}
			if frame.eventType == "" {
				return true
			}
			event, parseErr := jsonParse(string(frame.payload))
			if parseErr != nil {
				streamErr = parseErr
				return false
			}
			switch frame.eventType {
			case "messageStart":
				output.StopReason = "pending"
			case "contentBlockStart":
				start := objField(event, "start")
				if toolUse := objField(start, "toolUse"); toolUse != nil {
					id, _ := strField(toolUse, "toolUseId")
					name, _ := strField(toolUse, "name")
					output.Content = append(output.Content, piContent{Type: piToolCall, ID: id, Name: name, Arguments: newJSObject()})
					index := len(output.Content) - 1
					blockIndex := int(numOr(event, "contentBlockIndex"))
					openBlocks[blockIndex] = &bedrockOpenBlock{contentIndex: index, arguments: &toolCallArgumentText{}}
					blockOrder = append(blockOrder, blockIndex)
					push(piEvent{Type: "toolcall_start", ContentIndex: index, ToolID: id, ToolName: name})
				}
			case "contentBlockDelta":
				blockIndex := int(numOr(event, "contentBlockIndex"))
				delta := objField(event, "delta")
				open := openBlocks[blockIndex]
				if delta != nil {
					if text, ok := strField(delta, "text"); ok {
						if open == nil {
							output.Content = append(output.Content, piContent{Type: piText})
							open = &bedrockOpenBlock{contentIndex: len(output.Content) - 1}
							openBlocks[blockIndex] = open
							blockOrder = append(blockOrder, blockIndex)
							push(piEvent{Type: "text_start", ContentIndex: open.contentIndex})
						}
						if output.Content[open.contentIndex].Type == piText {
							output.Content[open.contentIndex].Text += text
							push(piEvent{Type: "text_delta", ContentIndex: open.contentIndex, Delta: text})
						}
					} else if toolUse := objField(delta, "toolUse"); toolUse != nil && open != nil && open.arguments != nil {
						input, _ := strField(toolUse, "input")
						output.Content[open.contentIndex].Arguments = open.arguments.append(input)
						push(piEvent{Type: "toolcall_delta", ContentIndex: open.contentIndex, Delta: input})
					} else if reasoning := objField(delta, "reasoningContent"); reasoning != nil {
						if open == nil {
							signature := ""
							output.Content = append(output.Content, piContent{Type: piThinking, ThinkingSignature: &signature})
							open = &bedrockOpenBlock{contentIndex: len(output.Content) - 1}
							openBlocks[blockIndex] = open
							blockOrder = append(blockOrder, blockIndex)
							push(piEvent{Type: "thinking_start", ContentIndex: open.contentIndex})
						}
						if output.Content[open.contentIndex].Type == piThinking {
							block := &output.Content[open.contentIndex]
							if text, ok := strField(reasoning, "text"); ok && text != "" {
								block.Thinking += text
								push(piEvent{Type: "thinking_delta", ContentIndex: open.contentIndex, Delta: text})
							}
							if signature, ok := strField(reasoning, "signature"); ok && signature != "" && (block.Redacted == nil || !*block.Redacted) {
								current := ""
								if block.ThinkingSignature != nil {
									current = *block.ThinkingSignature
								}
								block.ThinkingSignature = strPtr(current + signature)
							}
							// Encrypted reasoning arrives as base64 blob chunks.
							if chunks, ok := anyField(reasoning, "redactedContent"); ok {
								if list, isList := chunks.([]any); isList && len(list) > 0 {
									open.redactedChunks = append(open.redactedChunks, list...)
								}
							}
						}
					}
				}
			case "contentBlockStop":
				blockIndex := int(numOr(event, "contentBlockIndex"))
				open := openBlocks[blockIndex]
				if open == nil {
					return true
				}
				delete(openBlocks, blockIndex)
				block := &output.Content[open.contentIndex]
				switch block.Type {
				case piText:
					push(piEvent{Type: "text_end", ContentIndex: open.contentIndex, Content: block.Text})
				case piThinking:
					flushBedrockRedacted(open, output)
					push(piEvent{Type: "thinking_end", ContentIndex: open.contentIndex, Content: block.Thinking})
				case piToolCall:
					if open.arguments != nil {
						args, argsErr := open.arguments.finish()
						block.Arguments, block.ArgumentsError = args, argsErr
					}
					call := *block
					push(piEvent{Type: "toolcall_end", ContentIndex: open.contentIndex, ToolCall: &call})
				}
			case "messageStop":
				rawStop, _ = strField(event, "stopReason")
				stopReason, errorMessage := bedrockStopReason(rawStop)
				output.StopReason = stopReason
				if errorMessage != "" {
					output.ErrorMessage = &errorMessage
				}
			case "metadata":
				if usage := objField(event, "usage"); usage != nil {
					input := int(numOr(usage, "inputTokens"))
					out := int(numOr(usage, "outputTokens"))
					output.Usage.Input = input
					output.Usage.Output = out
					output.Usage.CacheRead = int(numOr(usage, "cacheReadInputTokens"))
					output.Usage.CacheWrite = int(numOr(usage, "cacheWriteInputTokens"))
					total := int(numOr(usage, "totalTokens"))
					if total == 0 {
						total = input + out
					}
					output.Usage.TotalTokens = total
				}
			}
			return true
		})
		if stopped {
			return
		}
		if readErr != nil && streamErr == nil {
			streamErr = readErr
		}
		if streamErr != nil {
			flushBedrockOpenBlocks(openBlocks, output, blockOrder)
			fail(streamErr)
			return
		}
		if aborted(options.Signal) {
			fail(&piError{message: "Request was aborted"})
			return
		}
		if output.StopReason == "pending" {
			fail(&piError{message: "Bedrock stream ended without a stop reason"})
			return
		}
		if output.StopReason == "error" || output.StopReason == "aborted" {
			message := "An unknown error occurred"
			if output.ErrorMessage != nil && *output.ErrorMessage != "" {
				message = *output.ErrorMessage
			}
			fail(&piError{message: message})
			return
		}
		flushBedrockOpenBlocks(openBlocks, output, blockOrder)
		push(piEvent{Type: "done", Message: output})
	}
}

// bedrockOpenBlock is the stream state of one content block.
type bedrockOpenBlock struct {
	contentIndex   int
	arguments      *toolCallArgumentText
	redactedChunks []any
}

func flushBedrockRedacted(open *bedrockOpenBlock, output *piMessage) {
	if open.redactedChunks == nil || open.contentIndex >= len(output.Content) {
		return
	}
	block := &output.Content[open.contentIndex]
	if block.Type != piThinking {
		return
	}
	chunks := make([]byte, 0, len(open.redactedChunks))
	for _, chunk := range open.redactedChunks {
		if text, ok := chunk.(string); ok {
			if decoded, err := base64ToBytes(text); err == nil {
				chunks = append(chunks, decoded...)
			}
		}
	}
	block.ThinkingSignature = strPtr(bytesToBase64(chunks))
	open.redactedChunks = nil
}

func flushBedrockOpenBlocks(openBlocks map[int]*bedrockOpenBlock, output *piMessage, order []int) {
	for _, index := range order {
		if open := openBlocks[index]; open != nil {
			flushBedrockRedacted(open, output)
		}
	}
	for key := range openBlocks {
		delete(openBlocks, key)
	}
}

// bedrockStopReason is mapStopReason.
func bedrockStopReason(reason string) (string, string) {
	switch reason {
	case "end_turn", "stop_sequence":
		return "stop", ""
	case "max_tokens", "model_context_window_exceeded":
		return "length", ""
	case "tool_use":
		return "toolUse", ""
	}
	if reason != "" {
		return "error", "Provider stopped with: " + reason
	}
	return "error", ""
}

// formatBedrockError is formatBedrockError.
func formatBedrockError(err error) string {
	var named *bedrockServiceError
	if errors.As(err, &named) {
		prefix := named.name
		if mapped, ok := bedrockErrorPrefixes[named.name]; ok {
			prefix = mapped
		}
		return prefix + ": " + named.message
	}
	return withCauseDetail(err)
}

// bedrockServiceError is a Bedrock SDK exception (name + message).
type bedrockServiceError struct {
	name    string
	message string
}

func (e *bedrockServiceError) Error() string { return e.message }

// bedrockHTTPError is the SDK exception for a non-2xx ConverseStream answer.
func bedrockHTTPError(response *http.Response, body string) error {
	name := ""
	for _, header := range []string{"X-Amzn-Errortype", "X-Amz-Error-Type", "X-Amzn-ErrorType"} {
		if value := response.Header.Get(header); value != "" {
			name = value
			break
		}
	}
	if index := strings.Index(name, ":"); index >= 0 {
		name = name[:index]
	}
	message := body
	if parsed, parseErr := jsonParse(body); parseErr == nil {
		if text, ok := strField(parsed, "message"); ok && text != "" {
			message = text
		}
	}
	if strings.Contains(strings.ToLower(message), "data retention mode") {
		message += " See https://docs.aws.amazon.com/bedrock/latest/userguide/data-retention.html for supported data retention modes."
	}
	if name == "" {
		name = "Unknown"
	}
	if name == "Unknown" {
		return &bedrockServiceError{name: "Unknown", message: message}
	}
	return &bedrockServiceError{name: name, message: message}
}

var bedrockUnsafeIDChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// bedrockNormalizeToolCallID is normalizeToolCallId.
func bedrockNormalizeToolCallID(id string) string {
	sanitized := bedrockUnsafeIDChars.ReplaceAllString(id, "_")
	if len(sanitized) > 64 {
		sanitized = sanitized[:64]
	}
	return sanitized
}

// bedrockEscapeModelID is encodeURIComponent for the model id path segment
// (":" and "/" are escaped; ARNs and inference profiles depend on it).
func bedrockEscapeModelID(id string) string {
	var b strings.Builder
	for _, r := range []byte(id) {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.' || r == '~' {
			b.WriteByte(r)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", r)
	}
	return b.String()
}

// bedrockIsAnthropicClaude is isAnthropicClaudeModel.
func bedrockIsAnthropicClaude(model *piModel) bool {
	id := strings.ToLower(model.ID)
	name := strings.ToLower(model.Name)
	return strings.Contains(id, "anthropic.claude") || strings.Contains(id, "anthropic/claude") ||
		strings.Contains(name, "anthropic.claude") || strings.Contains(name, "anthropic/claude") || strings.Contains(name, "claude")
}

// bedrockModelMatchCandidates is getModelMatchCandidates.
func bedrockModelMatchCandidates(model *piModel) []string {
	values := []string{model.ID}
	if model.Name != "" {
		values = append(values, model.Name)
	}
	var out []string
	for _, value := range values {
		lower := strings.ToLower(value)
		out = append(out, lower, bedrockSeparatorPattern.ReplaceAllString(lower, "-"))
	}
	return out
}

var bedrockSeparatorPattern = regexp.MustCompile(`[\s_.:]+`)

func bedrockCandidatesContain(model *piModel, needles ...string) bool {
	for _, candidate := range bedrockModelMatchCandidates(model) {
		for _, needle := range needles {
			if strings.Contains(candidate, needle) {
				return true
			}
		}
	}
	return false
}

func bedrockSupportsAdaptiveThinking(model *piModel) bool {
	return bedrockCandidatesContain(model, "opus-4-6", "opus-4-7", "opus-4-8", "opus-5", "sonnet-4-6", "sonnet-5", "haiku-5", "fable-5")
}

func bedrockSupportsNativeXhighEffort(model *piModel) bool {
	return bedrockCandidatesContain(model, "opus-4-7", "opus-4-8", "opus-5", "sonnet-5", "haiku-5", "fable-5")
}

func bedrockSupportsThinkingBlockBinding(model *piModel) bool {
	return bedrockCandidatesContain(model, "opus-4-7", "opus-4-8", "opus-5", "sonnet-5", "haiku-5", "fable-5")
}

// bedrockSupportsPromptCaching is supportsPromptCaching.
func bedrockSupportsPromptCaching(model *piModel, env map[string]string) bool {
	candidates := bedrockModelMatchCandidates(model)
	hasClaude := false
	for _, candidate := range candidates {
		if strings.Contains(candidate, "claude") {
			hasClaude = true
		}
	}
	if !hasClaude {
		return providerEnv("AWS_BEDROCK_FORCE_CACHE", env) == "1"
	}
	for _, candidate := range candidates {
		if strings.Contains(candidate, "fable-5") || strings.Contains(candidate, "opus-5") ||
			strings.Contains(candidate, "sonnet-5") || strings.Contains(candidate, "haiku-5") {
			return true
		}
		if strings.Contains(candidate, "-4-") || strings.Contains(candidate, "claude-3-7-sonnet") || strings.Contains(candidate, "claude-3-5-haiku") {
			return true
		}
	}
	return false
}

// resolveBedrockCacheRetention is resolveCacheRetention in the Bedrock file.
func resolveBedrockCacheRetention(retention string, env map[string]string) string {
	if retention != "" {
		return retention
	}
	if providerEnv("PI_CACHE_RETENTION", env) == "long" {
		return "long"
	}
	return "short"
}

// bedrockRequestBody builds the ConverseStream command input in the Smithy
// serializer's member order (the wire bytes carry that order).
func bedrockRequestBody(model *piModel, context []*piMessage, options piStreamOptions, cacheRetention string, inferenceMaxTokens int) (*jsObject, error) {
	messages, err := bedrockMessages(model, context, cacheRetention, options.Env)
	if err != nil {
		return nil, err
	}
	body := newJSObject().set("messages", messages)
	initial := getInitialSystemMessage(context)
	systemPrompt := ""
	if initial != nil {
		systemPrompt = systemMessageText(initial)
	}
	if blocks := bedrockSystemPrompt(systemPrompt, model, cacheRetention, options.Env); blocks != nil {
		body.set("system", blocks)
	}
	inference := newJSObject()
	if inferenceMaxTokens > 0 {
		inference.set("maxTokens", float64(inferenceMaxTokens))
	}
	if options.Temperature != nil {
		inference.set("temperature", *options.Temperature)
	}
	body.set("inferenceConfig", inference)
	if toolConfig := bedrockToolConfig(getCurrentTools(context), model); toolConfig != nil {
		body.set("toolConfig", toolConfig)
	}
	if fields := bedrockAdditionalModelRequestFields(model, options); fields != nil {
		body.set("additionalModelRequestFields", fields)
	}
	return body, nil
}

// bedrockSystemPrompt is buildSystemPrompt.
func bedrockSystemPrompt(systemPrompt string, model *piModel, cacheRetention string, env map[string]string) []any {
	if systemPrompt == "" {
		return nil
	}
	blocks := []any{newJSObject().set("text", sanitizeSurrogates(systemPrompt))}
	if cacheRetention != "none" && bedrockSupportsPromptCaching(model, env) {
		cachePoint := newJSObject().set("type", "default")
		if cacheRetention == "long" {
			cachePoint.set("ttl", "1h")
		}
		blocks = append(blocks, newJSObject().set("cachePoint", cachePoint))
	}
	return blocks
}

// bedrockMessages is convertMessages.
func bedrockMessages(model *piModel, context []*piMessage, cacheRetention string, env map[string]string) ([]any, error) {
	result := []any{}
	transformed := transformMessages(bedrockWithoutInitialSystem(context), model, func(id string, _ *piModel, _ *piMessage) string {
		return bedrockNormalizeToolCallID(id)
	})
	for i := 0; i < len(transformed); i++ {
		message := transformed[i]
		switch message.Role {
		case roleUser:
			content := []any{}
			if message.UserText != nil {
				content = append(content, bedrockRequiredText(*message.UserText))
			} else {
				for _, item := range message.Content {
					switch item.Type {
					case piText:
						if block := bedrockNonBlankText(item.Text); block != nil {
							content = append(content, block)
						}
					case piImage:
						image, err := bedrockImageBlock(item.MimeType, item.Data)
						if err != nil {
							return nil, err
						}
						content = append(content, image)
					}
				}
				if len(content) == 0 {
					content = append(content, bedrockRequiredText(""))
				}
			}
			result = append(result, newJSObject().set("role", "user").set("content", content))
		case roleAssistant:
			if len(message.Content) == 0 {
				continue
			}
			blocks := []any{}
			for _, block := range message.Content {
				switch block.Type {
				case piText:
					if textBlock := bedrockNonBlankText(block.Text); textBlock != nil {
						blocks = append(blocks, textBlock)
					}
				case piToolCall:
					arguments := block.Arguments
					if arguments == nil {
						arguments = newJSObject()
					}
					blocks = append(blocks, newJSObject().set("toolUse", newJSObject().
						set("toolUseId", block.ID).set("name", block.Name).set("input", arguments)))
				case piThinking:
					if model.compatBool("supportsReasoningReplay") != nil && !model.compatTrue("supportsReasoningReplay") {
						continue
					}
					thinking := sanitizeSurrogates(block.Thinking)
					if strings.TrimSpace(thinking) == "" {
						continue
					}
					if bedrockIsAnthropicClaude(model) {
						if block.ThinkingSignature == nil || strings.TrimSpace(*block.ThinkingSignature) == "" {
							blocks = append(blocks, bedrockNonBlankText(thinking))
						} else {
							blocks = append(blocks, newJSObject().set("reasoningContent", newJSObject().set("reasoningText",
								newJSObject().set("text", thinking).set("signature", *block.ThinkingSignature))))
						}
					} else {
						blocks = append(blocks, newJSObject().set("reasoningContent", newJSObject().set("reasoningText",
							newJSObject().set("text", thinking))))
					}
				}
			}
			if len(blocks) == 0 {
				continue
			}
			result = append(result, newJSObject().set("role", "assistant").set("content", blocks))
		case roleToolResult:
			toolResults := []any{}
			j := i
			for j < len(transformed) && transformed[j].Role == roleToolResult {
				toolMessage := transformed[j]
				content := []any{}
				for _, part := range toolMessage.Content {
					if part.Type == piImage {
						image, err := bedrockImageBlock(part.MimeType, part.Data)
						if err != nil {
							return nil, err
						}
						content = append(content, image)
					} else if textBlock := bedrockNonBlankText(part.Text); textBlock != nil {
						content = append(content, textBlock)
					}
				}
				if len(content) == 0 {
					content = append(content, bedrockRequiredText(""))
				}
				status := "success"
				if toolMessage.IsError {
					status = "error"
				}
				toolResults = append(toolResults, newJSObject().set("toolResult", newJSObject().
					set("toolUseId", toolMessage.ToolCallID).set("content", content).set("status", status)))
				j++
			}
			i = j - 1
			result = append(result, newJSObject().set("role", "user").set("content", toolResults))
		}
	}
	if cacheRetention != "none" && bedrockSupportsPromptCaching(model, env) && len(result) > 0 {
		last, _ := result[len(result)-1].(*jsObject)
		if last != nil && lastRole(last) == "user" {
			if content, ok := arrField(last, "content"); ok {
				cachePoint := newJSObject().set("type", "default")
				if cacheRetention == "long" {
					cachePoint.set("ttl", "1h")
				}
				last.set("content", append(content, newJSObject().set("cachePoint", cachePoint)))
			}
		}
	}
	return result, nil
}

func lastRole(message *jsObject) string {
	role, _ := strField(message, "role")
	return role
}

func bedrockWithoutInitialSystem(context []*piMessage) []*piMessage {
	if len(context) > 0 && context[0].Role == roleSystem {
		return context[1:]
	}
	return context
}

func bedrockNonBlankText(text string) *jsObject {
	sanitized := sanitizeSurrogates(text)
	if strings.TrimSpace(sanitized) == "" {
		return nil
	}
	return newJSObject().set("text", sanitized)
}

func bedrockRequiredText(text string) *jsObject {
	if block := bedrockNonBlankText(text); block != nil {
		return block
	}
	return newJSObject().set("text", bedrockEmptyTextPlaceholder)
}

func bedrockImageBlock(mimeType, data string) (*jsObject, error) {
	format := ""
	switch mimeType {
	case "image/jpeg", "image/jpg":
		format = "jpeg"
	case "image/png":
		format = "png"
	case "image/gif":
		format = "gif"
	case "image/webp":
		format = "webp"
	default:
		return nil, fmt.Errorf("Unknown image type: %s", mimeType)
	}
	bytes, err := base64ToBytes(data)
	if err != nil {
		return nil, err
	}
	encoded := base64.StdEncoding.EncodeToString(bytes)
	return newJSObject().set("image", newJSObject().set("format", format).
		set("source", newJSObject().set("bytes", encoded))), nil
}

// bedrockToolConfig is convertToolConfig (strict tools are not configured in
// this build, so `strict` never appears).
func bedrockToolConfig(tools []piTool, model *piModel) *jsObject {
	if len(tools) == 0 {
		return nil
	}
	bedrockTools := make([]any, len(tools))
	for i, tool := range tools {
		params, err := jsParse(tool.Parameters)
		if err != nil {
			params = undefinedValue{}
		}
		spec := newJSObject().set("name", tool.Name).
			set("inputSchema", newJSObject().set("json", params)).
			set("description", tool.Description)
		bedrockTools[i] = newJSObject().set("toolSpec", spec)
	}
	return newJSObject().set("tools", bedrockTools)
}

// bedrockAdditionalModelRequestFields is buildAdditionalModelRequestFields.
func bedrockAdditionalModelRequestFields(model *piModel, options piStreamOptions) *jsObject {
	if !model.Reasoning {
		return nil
	}
	if !bedrockIsAnthropicClaude(model) {
		if !bedrockCandidatesContain(model, "gpt-") {
			effort := ""
			if model.ThinkingLevelMap != nil {
				level := options.Reasoning
				if level == "" {
					level = "off"
				}
				if mapped, ok := model.ThinkingLevelMap[level]; ok && mapped != nil {
					effort = *mapped
				}
			}
			if effort != "" {
				return newJSObject().set("reasoning_effort", effort)
			}
			return nil
		}
	}
	if options.Reasoning == "" {
		return nil
	}
	if bedrockIsAnthropicClaude(model) {
		govCloud := strings.HasPrefix(strings.ToLower(providerEnv("AWS_REGION", options.Env)), "us-gov-") ||
			strings.HasPrefix(strings.ToLower(model.ID), "us-gov.") || strings.HasPrefix(strings.ToLower(model.ID), "arn:aws-us-gov:")
		display := "summarized"
		if govCloud {
			display = ""
		}
		useBlockBinding := !govCloud && bedrockSupportsThinkingBlockBinding(model)
		if bedrockSupportsAdaptiveThinking(model) {
			thinking := newJSObject().set("type", "adaptive")
			if display != "" {
				thinking.set("display", display)
			}
			if useBlockBinding {
				thinking.set("block_binding", newJSObject().set("prefix_mismatch_behavior", "drop_block"))
			}
			fields := newJSObject().set("thinking", thinking).
				set("output_config", newJSObject().set("effort", bedrockThinkingEffort(model, options.Reasoning)))
			if useBlockBinding {
				fields.set("anthropic_beta", []any{"thinking-binding-controls-2026-08-01"})
			}
			return fields
		}
		defaultBudgets := map[string]float64{"minimal": 1024, "low": 2048, "medium": 8192, "high": 16384, "xhigh": 16384, "max": 16384}
		level := options.Reasoning
		if level == "xhigh" || level == "max" {
			level = "high"
		}
		budget := defaultBudgets[options.Reasoning]
		if custom, ok := options.ThinkingBudgets[level]; ok {
			budget = custom
		}
		thinking := newJSObject().set("type", "enabled").set("budget_tokens", budget)
		if display != "" {
			thinking.set("display", display)
		}
		fields := newJSObject().set("thinking", thinking)
		fields.set("anthropic_beta", []any{"interleaved-thinking-2025-05-14"})
		return fields
	}
	if bedrockCandidatesContain(model, "gpt-oss") {
		effort := map[string]string{"minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "high", "max": "high"}[options.Reasoning]
		return newJSObject().set("reasoning_effort", effort)
	}
	effort := map[string]string{"minimal": "low", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"}[options.Reasoning]
	if model.ThinkingLevelMap != nil {
		if mapped, ok := model.ThinkingLevelMap[options.Reasoning]; ok && mapped != nil {
			effort = *mapped
		}
	}
	return newJSObject().set("reasoning", newJSObject().set("effort", effort))
}

// bedrockThinkingEffort is mapThinkingLevelToEffort.
func bedrockThinkingEffort(model *piModel, level string) string {
	if level == "xhigh" && bedrockSupportsNativeXhighEffort(model) {
		return "xhigh"
	}
	if model.ThinkingLevelMap != nil {
		if mapped, ok := model.ThinkingLevelMap[level]; ok && mapped != nil {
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
