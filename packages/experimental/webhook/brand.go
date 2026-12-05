// Port of DSH packages/experimental/webhook/src/brand.ts.
//
// Opaque webhook identities shared by adapters, rules, and Session message
// sources. Go has no compile-time brands, so each identity is a distinct
// defined string type; the constructors mirror DSH's brand functions (which
// validate nothing — rule registration and adapters validate).

package webhook

// WebhookRuleID identifies one programmatic webhook rule.
type WebhookRuleID string

// WebhookSourceID identifies one configured webhook adapter instance.
type WebhookSourceID string

// WebhookDeliveryID identifies one provider delivery. The runtime assigns no
// deduplication semantics.
type WebhookDeliveryID string

// NewWebhookRuleID brands a webhook rule id.
func NewWebhookRuleID(value string) WebhookRuleID { return WebhookRuleID(value) }

// NewWebhookSourceID brands a configured webhook source id.
func NewWebhookSourceID(value string) WebhookSourceID { return WebhookSourceID(value) }

// NewWebhookDeliveryID brands a provider delivery id.
func NewWebhookDeliveryID(value string) WebhookDeliveryID { return WebhookDeliveryID(value) }
