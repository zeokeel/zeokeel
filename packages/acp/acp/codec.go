// Port of DSH packages/acp/acp/src/codec.ts.
//
// Pure translation between the harness lifecycle and the automation-only ACP
// wire.

package acp

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// TurnEndToStopReason maps a harness turn ending to ACP's terminal reason
// vocabulary.
func TurnEndToStopReason(reason session.TurnEndReason) StopReason {
	switch reason.Kind {
	case "completed":
		return StopEndTurn
	case "max-tokens":
		return StopMaxTokens
	// `cancelled` is reserved for explicit client cancellation (`session/cancel`)
	// and disposal, both settled out of band; a turn aborted by a hook or another
	// owner is ordinary quiescence and reports `end_turn`.
	case "aborted":
		return StopEndTurn
	case "interrupted":
		return StopCancelled
	case "blocked", "error":
		return StopEndTurn
	default:
		return StopEndTurn
	}
}
