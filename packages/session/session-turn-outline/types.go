// Port of DSH packages/session/session-turn-outline/src/types.ts (and the
// client.ts re-export).

package sessionturnoutline

import "github.com/zeokeel/zeokeel/packages/core/session"

// TurnOutlineEntry is one started turn's outline facts. JSON member order
// matches DSH.
type TurnOutlineEntry struct {
	// Turn is the host-assigned turn number.
	Turn int `json:"turn"`
	// Seq is the turn's `turn/start` event seq.
	Seq session.SessionSeq `json:"seq"`
	// Prompt is the bounded first-human-prompt preview; "" until one lands.
	Prompt string `json:"prompt"`
	// Response is the bounded final-response preview; "" until the turn ends with text.
	Response string `json:"response"`
}

// TurnOutlineState is the fold state: the served entries plus the open
// turn's response draft. The wire view projects only Turns; draft-only
// applies keep that slice's identity. States are immutable once returned.
type TurnOutlineState struct {
	Turns []TurnOutlineEntry `json:"turns"`
	Draft string             `json:"draft"`
}
