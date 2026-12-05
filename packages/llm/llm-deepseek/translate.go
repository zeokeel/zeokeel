// Port of DSH packages/llm/llm-deepseek/src/translate.ts.
//
// Translate Messages events while preserving block order and cumulative
// usage.

package llmdeepseek

import (
	"encoding/json"
	"fmt"
	"iter"
	"math"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

type translatedBlock struct {
	index   int
	content llm.ContentBlock
	replay  ReplayBlock
	closed  bool
	json    string
}

func malformed(detail string) error {
	return llm.NewLlmError("DeepSeek Messages stream: "+detail, "MALFORMED_RESPONSE", nil)
}

// requireString decodes a required string from provider JSON.
func requireString(value any) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", llm.NewLlmError("DeepSeek Messages expected a string field", "MALFORMED_RESPONSE", nil)
	}
	return text, nil
}

func isSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) && math.Abs(value) <= 1<<53-1
}

func indexOf(event sseEvent) (int, error) {
	number, ok := event.fields["index"].(float64)
	if !ok || !isSafeInteger(number) || number < 0 {
		return 0, malformed("invalid block index")
	}
	return int(number), nil
}

func updateUsage(usage *llm.TokenUsage, raw any) error {
	fields, err := object(raw, "MALFORMED_RESPONSE")
	if err != nil {
		return err
	}
	for _, key := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		value, present := fields[key]
		if !present {
			continue
		}
		number, ok := value.(float64)
		if !ok || !isSafeInteger(number) || number < 0 {
			return malformed("invalid " + key)
		}
		count := int(number)
		switch key {
		case "input_tokens":
			usage.InputTokens = count
		case "output_tokens":
			usage.OutputTokens = count
		case "cache_read_input_tokens":
			usage.CacheReadTokens = &count
		case "cache_creation_input_tokens":
			usage.CacheWriteTokens = &count
		}
	}
	return nil
}

// toolInputOf re-serializes `content_block.input` like JSON.stringify,
// keeping the provider's key order.
func toolInputOf(event sseEvent) (string, error) {
	var wire struct {
		ContentBlock struct {
			Input json.RawMessage `json:"input"`
		} `json:"content_block"`
	}
	if err := json.Unmarshal(event.raw, &wire); err != nil || wire.ContentBlock.Input == nil {
		return "", llm.NewLlmError("DeepSeek Messages expected a JSON object", "MALFORMED_RESPONSE", nil)
	}
	encoded, node, err := stringifyJSON(wire.ContentBlock.Input)
	if err != nil || node.kind != '{' {
		return "", llm.NewLlmError("DeepSeek Messages expected a JSON object", "MALFORMED_RESPONSE", nil)
	}
	return string(encoded), nil
}

func startBlock(event sseEvent, index int) (*translatedBlock, error) {
	native, err := object(event.fields["content_block"], "MALFORMED_RESPONSE")
	if err != nil {
		return nil, err
	}
	block := &translatedBlock{index: index}
	switch native["type"] {
	case "text":
		text, err := requireString(native["text"])
		if err != nil {
			return nil, err
		}
		block.content, block.replay = llm.TextBlock(text), ReplayBlock{Type: llm.BlockText}
	case "thinking":
		text, err := requireString(native["thinking"])
		if err != nil {
			return nil, err
		}
		block.content, block.replay = llm.ReasoningBlock(text), ReplayBlock{Type: llm.BlockReasoning}
		if signature, present := native["signature"]; present {
			text, err := requireString(signature)
			if err != nil {
				return nil, err
			}
			block.replay.Signature = &text
		}
	case "tool_use":
		id, err := requireString(native["id"])
		if err != nil {
			return nil, err
		}
		name, err := requireString(native["name"])
		if err != nil {
			return nil, err
		}
		arguments, err := toolInputOf(event)
		if err != nil {
			return nil, err
		}
		block.content = llm.ToolCallBlock(llm.ToolCallID(id), name, arguments)
		if id == "" || name == "" {
			return nil, malformed("empty tool identity")
		}
		block.replay = ReplayBlock{Type: llm.BlockToolCall}
	default:
		return nil, llm.NewLlmError(fmt.Sprintf("DeepSeek Messages does not support response block %s", jsString(native["type"])), "UNSUPPORTED_CONTENT", nil)
	}
	return block, nil
}

func deltaChunk(block *translatedBlock, raw any) (*llm.StreamChunk, error) {
	delta, err := object(raw, "MALFORMED_RESPONSE")
	if err != nil {
		return nil, err
	}
	content := &block.content
	switch {
	case delta["type"] == "text_delta" && content.Type == llm.BlockText:
		text, err := requireString(delta["text"])
		if err != nil {
			return nil, err
		}
		content.Text += text
		chunk := llm.TextDeltaChunk(block.index, text)
		return &chunk, nil
	case delta["type"] == "thinking_delta" && content.Type == llm.BlockReasoning:
		text, err := requireString(delta["thinking"])
		if err != nil {
			return nil, err
		}
		content.Text += text
		chunk := llm.ReasoningDeltaChunk(block.index, text)
		return &chunk, nil
	case delta["type"] == "signature_delta" && content.Type == llm.BlockReasoning:
		text, err := requireString(delta["signature"])
		if err != nil {
			return nil, err
		}
		previous := ""
		if block.replay.Signature != nil {
			previous = *block.replay.Signature
		}
		block.replay.Signature = ptr(previous + text)
		return nil, nil
	case delta["type"] == "input_json_delta" && content.Type == llm.BlockToolCall:
		text, err := requireString(delta["partial_json"])
		if err != nil {
			return nil, err
		}
		block.json += text
		chunk := llm.ToolCallDeltaChunk(block.index, content.ID, nil, text)
		return &chunk, nil
	}
	return nil, malformed(fmt.Sprintf("unsupported delta %s for %s", jsString(delta["type"]), content.Type))
}

// refusal builds the failure for a `refusal` stop, keeping the provider's
// explanation such as blocked images.
func refusal(details any) error {
	suffix := ""
	if fields, ok := details.(map[string]any); ok {
		if explanation, ok := fields["explanation"].(string); ok && explanation != "" {
			suffix = ": " + explanation
		}
	}
	return llm.NewLlmError("DeepSeek refused to answer under its content safety review"+suffix, "CONTENT_REFUSED", nil)
}

func stopReason(raw any) (llm.FinishReason, error) {
	switch raw {
	case "end_turn", "stop_sequence":
		return llm.FinishReason{Kind: llm.FinishStop}, nil
	case "tool_use":
		return llm.FinishReason{Kind: llm.FinishToolCalls}, nil
	case "max_tokens":
		return llm.FinishReason{Kind: llm.FinishMaxTokens}, nil
	}
	return llm.FinishReason{}, malformed("unsupported stop reason " + jsString(raw))
}

// jsString is `String(value)` for JSON-shaped values.
func jsString(value any) string {
	switch v := value.(type) {
	case nil:
		return "undefined"
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		encoded, _ := json.Marshal(v)
		return string(encoded)
	case map[string]any:
		return "[object Object]"
	case []any:
		parts := make([]byte, 0)
		for i, item := range v {
			if i > 0 {
				parts = append(parts, ',')
			}
			if item != nil {
				parts = append(parts, jsString(item)...)
			}
		}
		return string(parts)
	}
	return fmt.Sprint(value)
}

var contentEvents = map[string]bool{
	"content_block_start": true, "content_block_delta": true, "content_block_stop": true, "message_delta": true, "message_stop": true,
}

// translate converts decoded SSE data into the Harness stream protocol:
// blocks, then final usage and a finish chunk on completion. A refusal yields
// final usage before failing with CONTENT_REFUSED.
func translate(events iter.Seq2[sseEvent, error], model string) llm.ChunkStream {
	return func(yield func(llm.StreamChunk, error) bool) {
		fail := func(err error) { yield(llm.StreamChunk{}, err) }
		blocks := map[int]*translatedBlock{}
		var ordered []*translatedBlock
		usage := llm.TokenUsage{}
		started := false
		var reason *llm.FinishReason
		var refused error
		for event, err := range events {
			if err != nil {
				fail(err)
				return
			}
			eventType := event.typ()
			if eventType == "message_start" {
				if started {
					fail(malformed("duplicate message_start"))
					return
				}
				message, err := object(event.fields["message"], "MALFORMED_RESPONSE")
				if err == nil {
					err = updateUsage(&usage, message["usage"])
				}
				if err != nil {
					fail(err)
					return
				}
				started = true
				continue
			}
			if !contentEvents[eventType] {
				// Anthropic permits additional event types; content-bearing events remain validated below.
				continue
			}
			if !started {
				fail(malformed("event precedes message_start"))
				return
			}
			switch eventType {
			case "content_block_start":
				wireIndex, err := indexOf(event)
				if err != nil {
					fail(err)
					return
				}
				if _, exists := blocks[wireIndex]; exists || reason != nil {
					fail(malformed("block starts after settlement or repeats an index"))
					return
				}
				block, err := startBlock(event, len(blocks))
				if err != nil {
					fail(err)
					return
				}
				blocks[wireIndex] = block
				ordered = append(ordered, block)
				if !yield(llm.BlockStartChunk(block.index, block.content.Type), nil) {
					return
				}
				switch block.content.Type {
				case llm.BlockText:
					if block.content.Text != "" && !yield(llm.TextDeltaChunk(block.index, block.content.Text), nil) {
						return
					}
				case llm.BlockReasoning:
					if block.content.Text != "" && !yield(llm.ReasoningDeltaChunk(block.index, block.content.Text), nil) {
						return
					}
				default:
					if !yield(llm.ToolCallDeltaChunk(block.index, block.content.ID, ptr(block.content.Name), ""), nil) {
						return
					}
				}
			case "content_block_delta", "content_block_stop":
				wireIndex, err := indexOf(event)
				if err != nil {
					fail(err)
					return
				}
				block := blocks[wireIndex]
				if block == nil || block.closed {
					fail(malformed("delta/stop without an open block"))
					return
				}
				if eventType == "content_block_delta" {
					chunk, err := deltaChunk(block, event.fields["delta"])
					if err != nil {
						fail(err)
						return
					}
					if chunk != nil && !yield(*chunk, nil) {
						return
					}
				} else {
					block.closed = true
					if block.content.Type == llm.BlockToolCall && len(block.json) > 0 {
						block.content.Arguments = block.json
					}
					if !yield(llm.BlockEndChunk(block.index, block.content), nil) {
						return
					}
				}
			case "message_delta":
				delta, err := object(event.fields["delta"], "MALFORMED_RESPONSE")
				if err != nil {
					fail(err)
					return
				}
				if delta["stop_reason"] == "refusal" {
					refused = refusal(delta["stop_details"])
				} else if stop, present := delta["stop_reason"]; present && stop != nil {
					next, err := stopReason(stop)
					if err != nil {
						fail(err)
						return
					}
					reason = &next
				}
				if raw, present := event.fields["usage"]; present {
					if err := updateUsage(&usage, raw); err != nil {
						fail(err)
						return
					}
				}
			default: // message_stop
				total := usage.InputTokens + usage.OutputTokens
				if usage.CacheReadTokens != nil {
					total += *usage.CacheReadTokens
				}
				if usage.CacheWriteTokens != nil {
					total += *usage.CacheWriteTokens
				}
				usage.TotalTokens = &total
				if refused != nil {
					// Tokens consumed before a refusal are billed, so report them before failing.
					if !yield(llm.UsageChunk(usage), nil) {
						return
					}
					fail(refused)
					return
				}
				unsettled := false
				for _, block := range ordered {
					unsettled = unsettled || !block.closed
				}
				if reason == nil || unsettled {
					fail(malformed("message_stop without settled blocks and stop reason"))
					return
				}
				if len(ordered) == 0 && reason.Kind == llm.FinishStop {
					fail(llm.NewLlmError("DeepSeek Messages returned no content", llm.EmptyResponseCode, nil))
					return
				}
				// Truncated tool JSON is retained in the stream, then pruned by the shared assembler.
				if reason.Kind != llm.FinishMaxTokens {
					for _, block := range ordered {
						if block.content.Type != llm.BlockToolCall {
							continue
						}
						node, err := parseOrderedJSON([]byte(block.content.Arguments))
						if err != nil {
							fail(malformed("tool input is invalid JSON"))
							return
						}
						if node.kind != '{' {
							fail(llm.NewLlmError("DeepSeek Messages expected a JSON object", "MALFORMED_RESPONSE", nil))
							return
						}
					}
				}
				if !yield(llm.UsageChunk(usage), nil) {
					return
				}
				replay := make([]ReplayBlock, 0, len(ordered))
				for _, block := range ordered {
					replay = append(replay, block.replay)
				}
				yield(llm.FinishChunk(*reason, ReplayState(model, replay)), nil)
				return
			}
		}
		fail(llm.NewLlmError("DeepSeek Messages stream ended before message_stop", "STREAM_CLOSED", nil))
	}
}
