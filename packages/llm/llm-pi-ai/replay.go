// Port of DSH packages/llm/llm-pi-ai/src/replay.ts.

package llmpiai

import (
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// parseArguments is replay.ts parseArguments.
func parseArguments(raw string) *jsObject {
	parsed, err := jsParse([]byte(raw))
	if obj, ok := parsed.(*jsObject); err == nil && ok {
		return obj
	}
	return newJSObject()
}

// toPiReplayState is replay.ts toPiReplayState (PiAiReplayResponse v2).
func toPiReplayState(message *piMessage, requestedModel string, prefixDigest string) *llm.ReplayEnvelope {
	response := newJSObject().set("kind", "pi-ai").set("version", float64(2)).set("api", message.API).
		set("provider", message.Provider).set("model", requestedModel)
	if message.ResponseModel != nil {
		response.set("responseModel", *message.ResponseModel)
	}
	if message.ResponseID != nil {
		response.set("responseId", *message.ResponseID)
	}
	if message.ProviderThinkingLevel != nil {
		response.set("providerThinkingLevel", *message.ProviderThinkingLevel)
	}
	response.set("stopReason", message.StopReason)
	if prefixDigest != "" {
		response.set("prefixDigest", prefixDigest)
	}
	blocks := make([]json.RawMessage, 0, len(message.Content))
	for _, block := range message.Content {
		o := newJSObject()
		switch block.Type {
		case piText:
			o.set("type", "text")
			if block.TextSignature != nil {
				o.set("textSignature", *block.TextSignature)
			}
		case piThinking:
			o.set("type", "reasoning")
			if block.ThinkingSignature != nil {
				o.set("thinkingSignature", *block.ThinkingSignature)
			}
			if block.Redacted != nil {
				o.set("redacted", *block.Redacted)
			}
		case piToolCall:
			o.set("type", "tool-call")
			if block.ThoughtSignature != nil {
				o.set("thoughtSignature", *block.ThoughtSignature)
			}
			if block.Namespace != nil {
				o.set("namespace", *block.Namespace)
			}
		default:
			continue
		}
		blocks = append(blocks, jsRaw(o))
	}
	return &llm.ReplayEnvelope{Response: jsRaw(response), Blocks: blocks}
}

const invalidReplayStateCode = "INVALID_REPLAY_STATE"

func invalidReplay(message string) error {
	return llm.NewLlmError("invalid pi-ai replay state: "+message, invalidReplayStateCode, nil)
}

type replayState struct {
	response *jsObject
	blocks   []*jsObject
}

func readReplayState(raw json.RawMessage) (*replayState, error) {
	value, err := jsParse(raw)
	envelope, ok := value.(*jsObject)
	if err != nil || !ok {
		return nil, invalidReplay("expected a replay envelope")
	}
	response := objField(envelope, "response")
	if response == nil {
		return nil, invalidReplay("expected a response object")
	}
	if kind, _ := strField(response, "kind"); kind != "pi-ai" {
		return nil, invalidReplay("unknown state kind")
	}
	if version, ok := numField(response, "version"); !ok || version != 2 {
		return nil, invalidReplay("unsupported version " + jsTemplate(fieldOrUndefined(response, "version")))
	}
	for _, key := range []string{"api", "provider", "model"} {
		if s, ok := strField(response, key); !ok || s == "" {
			return nil, invalidReplay(key + " must be a non-empty string")
		}
	}
	switch jsTemplate(fieldOrUndefined(response, "stopReason")) {
	case "stop", "length", "toolUse", "error", "aborted":
	default:
		return nil, invalidReplay("unknown stopReason")
	}
	for _, key := range []string{"responseModel", "responseId", "providerThinkingLevel", "prefixDigest"} {
		if v, present := response.get(key); present && !isUndefined(v) {
			if _, ok := v.(string); !ok {
				return nil, invalidReplay(key + " must be a string")
			}
		}
	}
	rawBlocks, ok := arrField(envelope, "blocks")
	if !ok {
		return nil, invalidReplay("blocks must be an array")
	}
	state := &replayState{response: response}
	for index, value := range rawBlocks {
		block, ok := value.(*jsObject)
		if !ok {
			return nil, invalidReplay(fmt.Sprintf("block %d must be an object", index))
		}
		switch jsTemplate(fieldOrUndefined(block, "type")) {
		case "text", "reasoning", "tool-call":
		default:
			return nil, invalidReplay(fmt.Sprintf("block %d has an unknown type", index))
		}
		for _, key := range []string{"textSignature", "thinkingSignature", "thoughtSignature", "namespace"} {
			if v, present := block.get(key); present {
				if _, ok := v.(string); !ok {
					return nil, invalidReplay(fmt.Sprintf("block %d %s must be a string", index, key))
				}
			}
		}
		if v, present := block.get("redacted"); present {
			if _, ok := v.(bool); !ok {
				return nil, invalidReplay(fmt.Sprintf("block %d redacted must be boolean", index))
			}
		}
		state.blocks = append(state.blocks, block)
	}
	return state, nil
}

func foreignAssistant(message llm.Message) (*piMessage, error) {
	var content []piContent
	hasToolCall := false
	for _, block := range message.Content {
		switch block.Type {
		case llm.BlockText:
			content = append(content, piContent{Type: piText, Text: block.Text})
		case llm.BlockReasoning:
			content = append(content, piContent{Type: piThinking, Thinking: block.Text})
		case llm.BlockToolCall:
			hasToolCall = true
			content = append(content, piContent{Type: piToolCall, ID: string(block.ID), Name: block.Name, Arguments: parseArguments(block.Arguments)})
		case llm.BlockImage:
			return nil, llm.NewLlmError("pi-ai chat history cannot represent structured assistant image output", "UNSUPPORTED_CONTENT", nil)
		}
	}
	stop := "stop"
	if hasToolCall {
		stop = "toolUse"
	}
	return &piMessage{Role: roleAssistant, Content: content, API: "dsh-foreign", Provider: message.Source.Provider, Model: message.Source.Model, StopReason: stop}, nil
}

func optionalStr(obj *jsObject, key string) *string {
	if s, ok := strField(obj, key); ok {
		return &s
	}
	return nil
}

func replayedAssistant(message llm.Message, digests prefixDigests) (*piMessage, error) {
	state, err := readReplayState(message.Source.ReplayState)
	if err != nil {
		return nil, err
	}
	provider, _ := strField(state.response, "provider")
	model, _ := strField(state.response, "model")
	if provider != message.Source.Provider {
		return nil, invalidReplay("provider does not match assistant source")
	}
	if model != message.Source.Model {
		return nil, invalidReplay("model does not match assistant source")
	}
	if len(state.blocks) != len(message.Content) {
		return nil, invalidReplay("block count does not match assistant content")
	}
	content := make([]piContent, len(message.Content))
	for index, block := range message.Content {
		replay := state.blocks[index]
		if t, _ := strField(replay, "type"); t != string(block.Type) {
			return nil, invalidReplay(fmt.Sprintf("block %d does not match assistant content", index))
		}
		switch block.Type {
		case llm.BlockText:
			content[index] = piContent{Type: piText, Text: block.Text, TextSignature: optionalStr(replay, "textSignature")}
		case llm.BlockReasoning:
			c := piContent{Type: piThinking, Thinking: block.Text, ThinkingSignature: optionalStr(replay, "thinkingSignature")}
			if redacted, ok := anyField(replay, "redacted"); ok {
				if b, ok := redacted.(bool); ok {
					c.Redacted = &b
				}
			}
			content[index] = c
		case llm.BlockToolCall:
			content[index] = piContent{Type: piToolCall, ID: string(block.ID), Name: block.Name, Arguments: parseArguments(block.Arguments),
				ThoughtSignature: optionalStr(replay, "thoughtSignature"), Namespace: optionalStr(replay, "namespace")}
		default:
			return nil, invalidReplay(fmt.Sprintf("block %d has an unsupported Harness type", index))
		}
	}
	api, _ := strField(state.response, "api")
	stop, _ := strField(state.response, "stopReason")
	assistant := &piMessage{
		Role: roleAssistant, Content: content, API: api, Provider: provider, Model: model,
		ResponseModel: optionalStr(state.response, "responseModel"), ResponseID: optionalStr(state.response, "responseId"),
		ProviderThinkingLevel: optionalStr(state.response, "providerThinkingLevel"), StopReason: stop,
	}
	if digest, ok := strField(state.response, "prefixDigest"); ok && digests != nil {
		digests[assistant] = digest
	}
	return assistant, nil
}

// toPiAssistant is replay.ts toPiAssistant.
func toPiAssistant(message llm.Message, onDegrade func(string), digests prefixDigests) (*piMessage, error) {
	if len(message.Source.ReplayState) == 0 || string(message.Source.ReplayState) == "null" {
		return foreignAssistant(message)
	}
	assistant, err := replayedAssistant(message, digests)
	if err == nil {
		return assistant, nil
	}
	var llmErr *llm.LlmError
	if le, ok := err.(*llm.LlmError); ok {
		llmErr = le
	}
	if llmErr == nil || llmErr.Failure.Code != invalidReplayStateCode {
		return nil, err
	}
	if onDegrade != nil {
		onDegrade(llmErr.Failure.Message)
	}
	return foreignAssistant(message)
}
