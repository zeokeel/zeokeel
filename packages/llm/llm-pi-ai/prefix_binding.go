// Port of DSH packages/llm/llm-pi-ai/src/prefix-binding.ts. The digest
// hashes the JSON.stringify image of pi-ai messages, which piMessage.toJS
// reproduces key for key.

package llmpiai

import (
	"crypto/sha256"
	"encoding/hex"
)

const (
	prefixBoundAPI = "anthropic-messages"
	digestSeed     = "dsh-llm-pi-ai/prefix-binding/v1"
)

func chainDigest(previous string, value any) string {
	h := sha256.New()
	h.Write([]byte(previous))
	h.Write([]byte{0})
	h.Write([]byte(jsStringify(value)))
	return hex.EncodeToString(h.Sum(nil))
}

func openToolRoundAssistant(messages []*piMessage) int {
	results := 0
	for index := len(messages) - 1; index >= 0; index-- {
		message := messages[index]
		if message.Role == roleAssistant {
			if results > 0 {
				return index
			}
			return -1
		}
		if message.Role != roleToolResult {
			return -1
		}
		results++
	}
	return -1
}

func signedThinking(block piContent) bool {
	return block.Type == piThinking && ((block.Redacted != nil && *block.Redacted) || (block.ThinkingSignature != nil && *block.ThinkingSignature != ""))
}

func withoutSignedThinking(message *piMessage) *piMessage {
	next := *message
	next.Content = nil
	for _, block := range message.Content {
		if !signedThinking(block) {
			next.Content = append(next.Content, block)
		}
	}
	if next.Content == nil {
		next.Content = []piContent{}
	}
	return &next
}

func contextHeadImage(context *piContext) *jsObject {
	head := newJSObject()
	if context.SystemPrompt != nil {
		head.set("systemPrompt", *context.SystemPrompt)
	} else {
		head.set("systemPrompt", nil)
	}
	if len(context.Tools) > 0 {
		tools := make([]any, len(context.Tools))
		for i, tool := range context.Tools {
			tools[i] = tool.toJS()
		}
		head.set("tools", tools)
	} else {
		head.set("tools", nil)
	}
	return head
}

// bindThinkingToPrefix is prefix-binding.ts bindThinkingToPrefix; digest is
// "" for protocols other than anthropic-messages.
func bindThinkingToPrefix(context *piContext, api string, digests prefixDigests, manualThinking bool, onOmitted func(count int)) (*piContext, string) {
	if api != prefixBoundAPI {
		return context, ""
	}
	kept := -1
	if manualThinking {
		kept = openToolRoundAssistant(context.Messages)
	}
	digest := chainDigest(digestSeed, contextHeadImage(context))
	var messages []*piMessage
	omitted := 0
	for index, original := range context.Messages {
		message := original
		if message.Role == roleAssistant && message.API == prefixBoundAPI && index != kept && digests[message] != digest {
			hasSigned := false
			for _, block := range message.Content {
				if signedThinking(block) {
					hasSigned = true
				}
			}
			if hasSigned {
				message = withoutSignedThinking(message)
				if messages == nil {
					messages = append([]*piMessage(nil), context.Messages...)
				}
				messages[index] = message
				omitted++
			}
		}
		digest = chainDigest(digest, message.toJS())
	}
	if messages == nil {
		return context, digest
	}
	onOmitted(omitted)
	next := *context
	next.Messages = messages
	return &next, digest
}
