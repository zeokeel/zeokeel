// Port of DSH packages/core/agent/src/projection.ts.
//
// Shared pure fold of the Session's turn and step events.

package agent

import (
	"errors"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// TurnBoundaryProjectionKey is the host projection key.
const TurnBoundaryProjectionKey = "turnBoundary"

func validateTurnBoundary(state *TurnBoundaryProjection) error {
	if state == nil {
		return errors.New("turnBoundary: expected an object")
	}
	for _, seq := range []*session.SessionSeq{state.OpenTurnStartSeq, state.LastStepStartSeq} {
		if seq != nil && (*seq < 0 || *seq > session.MaxSafeInteger) {
			return errors.New("turnBoundary: invalid SessionSeq")
		}
	}
	if b := state.LastStepBoundary; b != nil {
		if b.Kind != "start" && b.Kind != "end" {
			return errors.New(`turnBoundary: lastStepBoundary.kind must be "start" or "end"`)
		}
		if b.Seq < 0 || b.Seq > session.MaxSafeInteger {
			return errors.New("turnBoundary: invalid SessionSeq")
		}
	}
	if state.LastTurn < 0 {
		return errors.New("turnBoundary: lastTurn must be a non-negative integer")
	}
	return nil
}

func seqPointer(seq session.SessionSeq) *session.SessionSeq { return &seq }

// TurnBoundaryProjectionDefinition is the host projection of agent turn and
// step boundaries (stateVersion 2). Unrelated events keep the state pointer.
func TurnBoundaryProjectionDefinition() sessionprojection.ProjectionDefinition[*TurnBoundaryProjection] {
	return sessionprojection.ProjectionDefinition[*TurnBoundaryProjection]{
		Key:          TurnBoundaryProjectionKey,
		StateVersion: 2,
		StateSchema:  sessionprojection.DecodeJSONState(validateTurnBoundary),
		Init: func(session.SessionHeader, session.SessionLogOffset) *TurnBoundaryProjection {
			return &TurnBoundaryProjection{}
		},
		Apply: func(state *TurnBoundaryProjection, event session.SessionEvent) *TurnBoundaryProjection {
			switch event.Type {
			case session.EventTurnStart:
				data, err := session.DecodeData[session.TurnStartData](event)
				if err != nil {
					return state
				}
				next := *state
				next.OpenTurnStartSeq = seqPointer(event.Seq)
				next.LastTurn = data.Turn
				return &next
			case session.EventTurnEnd:
				next := *state
				next.OpenTurnStartSeq = nil
				return &next
			case session.EventStepStart:
				next := *state
				next.LastStepStartSeq = seqPointer(event.Seq)
				next.LastStepBoundary = &StepBoundary{Kind: "start", Seq: event.Seq}
				return &next
			case session.EventStepEnd:
				next := *state
				next.LastStepBoundary = &StepBoundary{Kind: "end", Seq: event.Seq}
				return &next
			default:
				return state
			}
		},
	}
}
