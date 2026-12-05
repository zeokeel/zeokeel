// Port of DSH packages/core/agent/src/consumed-work.ts.
//
// How one agent log accounts for the work it consumed. The turn and step
// vocabulary alone cannot answer this: a turn that stops before its first
// step leaves a `turn/end` shaped exactly like the balanced no-op turns a
// rejection or an empty claim produces. The missing fact is the inbox's own
// record: each mutation logs `removedCount` and a cancellation is marked
// `outcome: 'canceled'`, which separates a turn claiming its input from work
// being dropped unrun.

package agent

import "github.com/zeokeel/zeokeel/packages/core/session"

// ConsumedWork is how one agent log accounts for the work it consumed.
type ConsumedWork struct {
	// End is the latest closed turn that accounts for consumed work: one that
	// entered a model step, or one that claimed inbox input and then failed,
	// was stopped, or was rejected. Nil when no turn closed over any work.
	End *session.SessionEvent
	// DroppedUnrun reports whether accepted work was cancelled out of the
	// inbox, unrun, after that turn.
	DroppedUnrun bool
}

// ConsumedWorkFoldState is a ConsumedWork account and the open turns that
// FoldConsumedWorkForEvent reads its next event against.
type ConsumedWorkFoldState struct {
	ConsumedWork
	// Open is the turn currently open, which a claim is credited to; nil when
	// none.
	Open *int
	// Stepped are turns that entered a model step and have not closed.
	Stepped map[int]struct{}
	// Claimed are turns that claimed inbox input and have not closed.
	Claimed map[int]struct{}
}

// accountsForClaim reports whether a turn that consumed input but never
// reached a step ends in a way that accounts for that input. Only a
// `completed` end does not; an unnameable ending over consumed input must
// not read as success.
func accountsForClaim(reason session.TurnEndReason) bool {
	return reason.Kind != session.TurnEndCompleted
}

// FoldConsumedWork folds one agent log, or an owned suffix of one, into its
// account of consumed work.
func FoldConsumedWork(events []session.SessionEvent) ConsumedWork {
	var state *ConsumedWorkFoldState
	for _, event := range events {
		state = FoldConsumedWorkForEvent(state, event)
	}
	if state == nil {
		return ConsumedWork{}
	}
	return state.ConsumedWork
}

// FoldConsumedWorkForEvent advances a FoldConsumedWork fold by the next
// event of its log or suffix. state is the fold over the preceding events
// (nil before the first); its turn sets are updated and carried into the
// result, so advance each state once.
func FoldConsumedWorkForEvent(state *ConsumedWorkFoldState, event session.SessionEvent) *ConsumedWorkFoldState {
	if state == nil {
		state = &ConsumedWorkFoldState{Stepped: map[int]struct{}{}, Claimed: map[int]struct{}{}}
	}
	next := &ConsumedWorkFoldState{ConsumedWork: state.ConsumedWork, Open: state.Open, Stepped: state.Stepped, Claimed: state.Claimed}
	switch event.Type {
	case session.EventTurnStart:
		if data, err := session.DecodeData[session.TurnStartData](event); err == nil {
			turn := data.Turn
			next.Open = &turn
		}
	case session.EventStepStart:
		if data, err := session.DecodeData[session.StepData](event); err == nil {
			next.Stepped[data.Turn] = struct{}{}
		}
	case EventInboxSpliced:
		data, err := session.DecodeData[InboxSplicedData](event)
		if err != nil || data.RemovedCount == nil {
			break
		}
		// A replacement keeps the work pending under a new identity, so only a
		// cancellation that leaves nothing behind drops it.
		if data.Outcome == InboxOutcomeCanceled {
			next.DroppedUnrun = next.DroppedUnrun || len(data.Inserted) == 0
		} else if next.Open != nil {
			// Claims are the loop's own step-boundary reads, always inside a turn.
			next.Claimed[*next.Open] = struct{}{}
		}
	case session.EventTurnEnd:
		data, err := session.DecodeData[session.TurnEndData](event)
		if err != nil {
			break
		}
		next.Open = nil
		_, hadStep := next.Stepped[data.Turn]
		delete(next.Stepped, data.Turn)
		_, hadClaim := next.Claimed[data.Turn]
		delete(next.Claimed, data.Turn)
		if hadStep || (hadClaim && accountsForClaim(data.Reason)) {
			end := event
			next.End = &end
			// Anything dropped before this turn closed is what its own ending
			// reports; only a later drop is still unaccounted for.
			next.DroppedUnrun = false
		}
	}
	return next
}
