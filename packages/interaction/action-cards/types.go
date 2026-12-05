// Port of DSH packages/interaction/action-cards/src/types.ts.
//
// Card proposals, recorded decisions and user-action results shared by every
// action kind.

package actioncards

import (
	"encoding/json"
	"fmt"
)

// ActionCardFields are kind-defined JSON fields of a proposal or decision (a
// JSON object, kept verbatim so member order survives); each kind validates
// its own fields.
type ActionCardFields = json.RawMessage

// ActionCardId is the id of one card in its Session: the id of the
// assistant message whose answer holds the card's block.
type ActionCardId string

// ActionCardFence is the language of the fenced answer block that offers a
// card.
type ActionCardFence = string

// ActionCardProposal is one card admitted from an `action-card` block.
type ActionCardProposal struct {
	CardID ActionCardId `json:"cardId"`
	// Turn is the turn whose answer the card follows.
	Turn int `json:"turn"`
	// Action is the registered action kind the card names.
	Action string `json:"action"`
	Title  string `json:"title"`
	// Brief is what the action does, in the user's language.
	Brief string `json:"brief"`
	// Details are the fields the kind's skill asks for.
	Details ActionCardFields `json:"details"`
}

// ActionCardDecision is the latest recorded decision of one card. Kinds
// define their own phases alongside the shared `dismissed` phase.
type ActionCardDecision struct {
	CardID ActionCardId `json:"cardId"`
	Action string       `json:"action"`
	Phase  string       `json:"phase"`
	// Data are kind-defined fields such as a chosen location (nil = absent).
	Data ActionCardFields `json:"data,omitempty"`
}

// ActionCardView is the open-Session proposals and decisions by card id,
// excluded from Session summaries.
type ActionCardView struct {
	Proposals map[string]ActionCardProposal `json:"proposals"`
	Decisions map[string]ActionCardDecision `json:"decisions"`
}

// ActionCardResult is the result of a user action: `accepted` starts
// background work that records its own progress; `settled` returns the
// decision now in effect; `refused` changed nothing; `unconfirmed` lost its
// outcome to an unloading owner.
type ActionCardResult struct {
	Status   string
	Decision *ActionCardDecision
	Reason   string
}

// Accepted is `{status:'accepted'}`.
func Accepted() ActionCardResult { return ActionCardResult{Status: "accepted"} }

// Settled is `{status:'settled', decision}`.
func Settled(decision ActionCardDecision) ActionCardResult {
	return ActionCardResult{Status: "settled", Decision: &decision}
}

// Refused is `{status:'refused', reason}`.
func Refused(reason string) ActionCardResult {
	return ActionCardResult{Status: "refused", Reason: reason}
}

// Unconfirmed is `{status:'unconfirmed', reason}`.
func Unconfirmed(reason string) ActionCardResult {
	return ActionCardResult{Status: "unconfirmed", Reason: reason}
}

// MarshalJSON writes the DSH union.
func (r ActionCardResult) MarshalJSON() ([]byte, error) {
	switch r.Status {
	case "accepted":
		return json.Marshal(struct {
			Status string `json:"status"`
		}{r.Status})
	case "settled":
		return json.Marshal(struct {
			Status   string              `json:"status"`
			Decision *ActionCardDecision `json:"decision"`
		}{r.Status, r.Decision})
	case "refused", "unconfirmed":
		return json.Marshal(struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		}{r.Status, r.Reason})
	}
	return nil, fmt.Errorf("action-cards: unknown result status %q", r.Status)
}

// UnmarshalJSON reads the DSH union.
func (r *ActionCardResult) UnmarshalJSON(data []byte) error {
	var raw struct {
		Status   string              `json:"status"`
		Decision *ActionCardDecision `json:"decision"`
		Reason   string              `json:"reason"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*r = ActionCardResult{Status: raw.Status, Decision: raw.Decision, Reason: raw.Reason}
	return nil
}
