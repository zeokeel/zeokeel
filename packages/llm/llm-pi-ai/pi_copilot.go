// Go-only: pi-ai api/github-copilot-headers.js. GitHub Copilot wants three
// request-scoped headers the rest of the catalog does not: who initiated the
// turn, that the request is a conversation edit, and whether images are
// attached. Every protocol adds them when the model's provider is
// `github-copilot`.
//
// The provider itself is otherwise plain: its models come from the catalog with
// their own `headers` (Editor-Version and friends), and its OAuth login
// supplies the account's endpoint through `toAuth`'s baseUrl.

package llmpiai

// inferCopilotInitiator is inferCopilotInitiator: a turn whose last message is
// the human's is user-initiated, anything else is the agent continuing.
func inferCopilotInitiator(messages []*piMessage) string {
	if len(messages) == 0 {
		return "user"
	}
	if messages[len(messages)-1].Role != roleUser {
		return "agent"
	}
	return "user"
}

// hasCopilotVisionInput is hasCopilotVisionInput: a user or tool-result message
// carrying an image.
func hasCopilotVisionInput(messages []*piMessage) bool {
	for _, message := range messages {
		if message.Role != roleUser && message.Role != roleToolResult {
			continue
		}
		for _, block := range message.Content {
			if block.Type == piImage {
				return true
			}
		}
	}
	return false
}

// buildCopilotDynamicHeaders is buildCopilotDynamicHeaders.
func buildCopilotDynamicHeaders(messages []*piMessage) *headerList {
	headers := newHeaderList().
		set("X-Initiator", inferCopilotInitiator(messages)).
		set("Openai-Intent", "conversation-edits")
	if hasCopilotVisionInput(messages) {
		headers.set("Copilot-Vision-Request", "true")
	}
	return headers
}
