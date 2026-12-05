// Port of DSH packages/llm/llm-deepseek/src/replay.ts.
//
// Minimal native thinking metadata; durable Harness blocks own all response
// text.

package llmdeepseek

import (
	"encoding/json"
	"errors"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// ReplayBlock is the index-aligned metadata retained alongside each emitted
// Harness block.
type ReplayBlock struct {
	Type      string
	Signature *string
}

// MarshalJSON writes `{type, signature?}`.
func (b ReplayBlock) MarshalJSON() ([]byte, error) {
	w := newObjectWriter()
	w.field("type", b.Type)
	if b.Signature != nil {
		w.field("signature", *b.Signature)
	}
	return w.bytes()
}

// object rejects malformed JSON objects at provider and durable-data reads.
func object(value any, code string) (map[string]any, error) {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, llm.NewLlmError("DeepSeek Messages expected a JSON object", code, nil)
	}
	return fields, nil
}

// ReplayState constructs response metadata without duplicating the assistant
// text: the versioned envelope persisted by the existing assembler.
func ReplayState(model string, blocks []ReplayBlock) *llm.ReplayEnvelope {
	response := newObjectWriter()
	response.field("kind", "deepseek-messages")
	response.field("version", 1)
	response.field("model", model)
	encoded, _ := response.bytes()
	envelope := &llm.ReplayEnvelope{Response: encoded, Blocks: make([]json.RawMessage, 0, len(blocks))}
	for _, block := range blocks {
		raw, _ := block.MarshalJSON()
		envelope.Blocks = append(envelope.Blocks, raw)
	}
	return envelope
}

// readReplay validates native replay, discarding unusable metadata before
// serializing durable content. It returns index-aligned metadata, nil for
// foreign, cross-model, or degraded history.
func readReplay(message llm.Message, model string, onDegrade func(reason string)) ([]ReplayBlock, error) {
	blocks, err := validateReplay(message, model)
	if err != nil {
		var failure *llm.LlmError
		if !errors.As(err, &failure) || failure.Code != "INVALID_REPLAY_STATE" {
			return nil, err
		}
		if onDegrade != nil {
			onDegrade(failure.Message)
		}
		return nil, nil
	}
	return blocks, nil
}

func validateReplay(message llm.Message, model string) ([]ReplayBlock, error) {
	if message.Source.Kind != llm.SourceModel || message.Source.ReplayState == nil {
		return nil, nil
	}
	fail := func(detail string) error {
		return llm.NewLlmError("DeepSeek Messages replay: "+detail, "INVALID_REPLAY_STATE", nil)
	}
	var raw any
	if err := json.Unmarshal(message.Source.ReplayState, &raw); err != nil {
		raw = nil
	}
	envelope, err := object(raw, "INVALID_REPLAY_STATE")
	if err != nil {
		return nil, err
	}
	response, err := object(envelope["response"], "INVALID_REPLAY_STATE")
	if err != nil {
		return nil, err
	}
	if response["kind"] != "deepseek-messages" || response["version"] != float64(1) {
		return nil, fail("unsupported kind or version")
	}
	responseModel, isString := response["model"].(string)
	if !isString || responseModel != message.Source.Model {
		return nil, fail("model does not match assistant source model")
	}
	list, ok := envelope["blocks"].([]any)
	if !ok || len(list) != len(message.Content) {
		return nil, fail("block count mismatch")
	}
	blocks := make([]ReplayBlock, 0, len(list))
	for index, value := range list {
		block, err := object(value, "INVALID_REPLAY_STATE")
		if err != nil {
			return nil, err
		}
		blockType, _ := block["type"].(string)
		if blockType != message.Content[index].Type ||
			(blockType != llm.BlockText && blockType != llm.BlockReasoning && blockType != llm.BlockToolCall) {
			return nil, fail("block type mismatch")
		}
		replay := ReplayBlock{Type: blockType}
		if signature, present := block["signature"]; present {
			text, isText := signature.(string)
			if blockType != llm.BlockReasoning || !isText {
				return nil, fail("invalid signature")
			}
			replay.Signature = &text
		}
		blocks = append(blocks, replay)
	}
	if responseModel != model {
		return nil, nil
	}
	return blocks, nil
}
