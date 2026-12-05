// Port of DSH packages/experimental/webhook/src/types.ts.
//
// Provider-neutral webhook deliveries, rules, and Session requests.

package webhook

import (
	"context"
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// MessageSourceKindWebhook is the `MessageSourceMap` member this package adds
// (DSH declaration merging on `@deepseek-ai/dsh-llm`): programmatic input
// admitted from one verified webhook rule.
const MessageSourceKindWebhook = "webhook"

// VerifiedWebhookDelivery is one authenticated and parsed provider delivery.
type VerifiedWebhookDelivery struct {
	// Kind is the provider family such as `github`.
	Kind string
	// Source is the configured adapter instance such as `primary-github`.
	Source WebhookSourceID
	// DeliveryID is the provider delivery identifier exposed in message
	// sources, never as built-in deduplication state.
	DeliveryID WebhookDeliveryID
	// Event is the provider-normalized lossless JSON.
	Event any
	// ReceivedAt is the host receipt time in Unix epoch milliseconds.
	ReceivedAt float64
}

// WebhookModelSelection is an optional explicit model route and output cap for
// a webhook-created Agent.
type WebhookModelSelection struct {
	// Provider is the registered provider route.
	Provider string `json:"provider"`
	// Model is the provider-owned model id.
	Model string `json:"model"`
	// MaxTokens is the optional positive output-token cap; nil = absent.
	MaxTokens *int `json:"maxTokens,omitempty"`
}

// WebhookSessionRequest is the sole runtime action: create and prompt one root
// Session.
type WebhookSessionRequest struct {
	// WorkspacePath is an existing local directory to resolve or create as a
	// Web Workspace.
	WorkspacePath string `json:"workspacePath"`
	// Title is the explicit Session title.
	Title string `json:"title"`
	// Prompt is the non-empty initial text prompt.
	Prompt string `json:"prompt"`
	// AgentPreset is the Agent composition mounted before publication.
	AgentPreset string `json:"agentPreset"`
	// PermissionPreset is the sandbox and approval preset applied before prompt
	// admission.
	PermissionPreset string `json:"permissionPreset"`
	// Model is the optional explicit route; nil uses the complete current
	// default, including reasoning effort.
	Model *WebhookModelSelection `json:"model,omitempty"`
}

// WebhookRule is trusted code that optionally creates one Session for a
// delivery.
type WebhookRule struct {
	// ID is the globally unique diagnostic identity.
	ID WebhookRuleID
	// Kind is the provider kind this rule receives.
	Kind string
	// Run runs arbitrary trusted code and optionally requests one Session. It
	// returns nil for no action. signal aborts when this registration or the
	// runtime unloads.
	Run func(signal context.Context, delivery VerifiedWebhookDelivery) (*WebhookSessionRequest, error)
}

// webhookSource builds the durable attribution of one webhook-admitted input.
// Field order follows DSH's object literal: kind, provider, source, deliveryId,
// ruleId, form, summary.
func webhookSource(delivery VerifiedWebhookDelivery, ruleID WebhookRuleID) llm.MessageSource {
	data := sf.NewObject(
		"kind", MessageSourceKindWebhook,
		"provider", delivery.Kind,
		"source", string(delivery.Source),
		"deliveryId", string(delivery.DeliveryID),
		"ruleId", string(ruleID),
		"form", llm.ContextFormNotice,
		"summary", llm.BoundContextSummary(delivery.Kind+" webhook handled by "+string(ruleID)),
	)
	encoded, err := json.Marshal(data)
	if err != nil {
		// sf.Object always encodes; a failure here would mean a non-JSON member
		// the constructor already refused.
		encoded = []byte(`{"kind":"webhook"}`)
	}
	return llm.MessageSource{Kind: MessageSourceKindWebhook, Raw: json.RawMessage(encoded)}
}
