// Port of DSH packages/credentials/authorization/src/types.ts.
//
// Wire-safe authorization types.

package authorization

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

// AuthorizationMethod is one way a flow can obtain its credential.
type AuthorizationMethod struct {
	// ID is flow-owned, echoed back when a caller picks this method.
	ID string `json:"id"`
	// Label is the user-facing label for a picker.
	Label string `json:"label"`
}

// AuthorizationNotice is a running flow's report to whoever is watching it.
// Never carries a secret.
type AuthorizationNotice struct {
	Message string `json:"message"`
	// URL is a page the human must open to continue.
	URL string `json:"url,omitempty"`
	// Code is a short code the human must enter on that page.
	Code string `json:"code,omitempty"`
}

// AuthorizationPromptOption is one choice offered by a `select` prompt.
type AuthorizationPromptOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Prompt kinds.
const (
	PromptText   = "text"
	PromptSecret = "secret"
	PromptSelect = "select"
)

// AuthorizationPrompt is a question a flow must have answered before it can
// continue. `secret` differs from `text` only in presentation; `select`
// answers with the chosen option's id.
type AuthorizationPrompt struct {
	// Signal withdraws this prompt alone, leaving the flow running (nil =
	// none).
	Signal context.Context `json:"-"`
	// Kind is PromptText, PromptSecret, or PromptSelect.
	Kind    string `json:"kind"`
	Message string `json:"message"`
	// Placeholder applies to text and secret prompts.
	Placeholder string `json:"placeholder,omitempty"`
	// Options applies to select prompts.
	Options []AuthorizationPromptOption `json:"options,omitempty"`
}

// AuthorizationStatus is how one attempt ended, as its own caller sees it.
type AuthorizationStatus = string

// AuthorizationSettlement additionally includes `failed`, seen only on the
// `authorization/settled` event.
type AuthorizationSettlement = string

// Statuses and settlements.
const (
	StatusAuthorized AuthorizationStatus     = "authorized"
	StatusCancelled  AuthorizationStatus     = "cancelled"
	SettlementFailed AuthorizationSettlement = "failed"
)

// AuthorizationOutcome is the result of one Begin attempt.
type AuthorizationOutcome struct {
	Status AuthorizationStatus `json:"status"`
}

// AuthorizationEntry is a registered flow as a surface sees it.
type AuthorizationEntry struct {
	Key      credentials.CredentialKey `json:"key"`
	Label    string                    `json:"label"`
	Methods  []AuthorizationMethod     `json:"methods"`
	InFlight bool                      `json:"inFlight"`
}
