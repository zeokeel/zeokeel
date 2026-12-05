// Port of DSH packages/experimental/webhook-github/src/types.ts.
//
// GitHub event values projected after signature verification.

package webhookgithub

import "encoding/json"

// GitHubJSONObject is a signed GitHub JSON object. Event-specific field
// validation belongs to each rule.
type GitHubJSONObject = map[string]any

// GitHubWebhookEvent is the provider event supplied to
// `WebhookRule<'github'>`.
type GitHubWebhookEvent struct {
	// Name is the raw `X-GitHub-Event` name such as `pull_request`.
	Name string `json:"name"`
	// Payload is the signed JSON object exactly as parsed from the request
	// body.
	Payload GitHubJSONObject `json:"payload"`
}

// GitHubEventValue projects a GitHub event into the lossless JSON value a
// VerifiedWebhookDelivery carries (DSH's plain `{name, payload}` object).
func GitHubEventValue(event GitHubWebhookEvent) map[string]any {
	return map[string]any{"name": event.Name, "payload": anything(event.Payload)}
}

// AsGitHubWebhookEvent decodes the delivery's projected JSON back into the typed
// view a `WebhookRule<'github'>` consumes.
func AsGitHubWebhookEvent(value any) (GitHubWebhookEvent, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return GitHubWebhookEvent{}, err
	}
	var event GitHubWebhookEvent
	if err := json.Unmarshal(encoded, &event); err != nil {
		return GitHubWebhookEvent{}, err
	}
	return event, nil
}

func anything(value any) any { return value }

// Event name and header constants (DSH wires the header names in handler.ts).
const (
	// HeaderSignature is GitHub's HMAC signature header.
	HeaderSignature = "X-Hub-Signature-256"
	// HeaderDelivery is GitHub's delivery identity header.
	HeaderDelivery = "X-GitHub-Delivery"
	// HeaderEvent is GitHub's event-name header.
	HeaderEvent = "X-GitHub-Event"
)
