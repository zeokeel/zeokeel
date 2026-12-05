// Port of DSH packages/core/agent-loop/src/inbox.ts.
//
// Driver-owned durable agent inbox projection and command facade.

package agentloop

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// InboxClaim is the claims for an unopened step: the current batch, and the
// batch an interrupted turn left behind.
type InboxClaim struct {
	Pending     []llm.Message `json:"pending"`
	Interrupted []llm.Message `json:"interrupted"`
}

// InboxProjectionState is the pending queues and the claims for an unopened
// step. Queues is the wire view; one pointer lets the view reuse its
// reference across claim-only changes. States are immutable: every change
// builds a new value.
type InboxProjectionState struct {
	Queues *coreagent.InboxState `json:"queues"`
	Claim  InboxClaim            `json:"claim"`
}

func queue(state *coreagent.InboxState, target coreagent.InboxTarget) []llm.Message {
	if target == coreagent.NextStep {
		return state.NextStep
	}
	return state.NextTurn
}

func nonNil(messages []llm.Message) []llm.Message {
	if messages == nil {
		return []llm.Message{}
	}
	return messages
}

// spliceQueue applies a normalized splice and checks message identities
// across both queues.
func spliceQueue(inbox *coreagent.InboxState, splice coreagent.InboxSplicedData, removedCount int) (*coreagent.InboxState, []llm.Message, error) {
	current := queue(inbox, splice.Target)
	next := make([]llm.Message, 0, len(current)-removedCount+len(splice.Inserted))
	next = append(next, current[:splice.Start]...)
	next = append(next, splice.Inserted...)
	next = append(next, current[splice.Start+removedCount:]...)
	removed := append([]llm.Message{}, current[splice.Start:splice.Start+removedCount]...)
	queues := &coreagent.InboxState{NextTurn: inbox.NextTurn, NextStep: inbox.NextStep}
	if splice.Target == coreagent.NextStep {
		queues.NextStep = next
	} else {
		queues.NextTurn = next
	}
	ids := map[llm.MessageID]bool{}
	for _, pending := range [][]llm.Message{queues.NextTurn, queues.NextStep} {
		for _, message := range pending {
			if ids[message.ID] {
				return nil, nil, fmt.Errorf(`message "%s" is already pending`, message.ID)
			}
			ids[message.ID] = true
		}
	}
	queues.NextTurn, queues.NextStep = nonNil(queues.NextTurn), nonNil(queues.NextStep)
	return queues, removed, nil
}

// applyInboxSplice folds one splice event into the state, refusing anything the
// log it is entering could not have produced (DSH `foldInboxSplice` without its
// rethrow).
func applyInboxSplice(state *InboxProjectionState, event session.SessionEvent) (*InboxProjectionState, error) {
	splice, err := session.DecodeData[coreagent.InboxSplicedData](event)
	if err != nil {
		return nil, err
	}
	switch splice.Target {
	case coreagent.NextTurn, coreagent.NextStep:
	default:
		return nil, errors.New("invalid inbox splice")
	}
	removedCount := 0
	if splice.RemovedCount != nil {
		removedCount = *splice.RemovedCount
	}
	length := len(queue(state.Queues, splice.Target))
	if splice.Start < 0 || splice.Start > length || removedCount < 0 || splice.Start+removedCount > length {
		return nil, errors.New("invalid inbox splice")
	}
	queues, removed, err := spliceQueue(state.Queues, splice, removedCount)
	if err != nil {
		return nil, err
	}
	if len(removed) == 0 {
		return &InboxProjectionState{Queues: queues, Claim: state.Claim}, nil
	}
	claim := state.Claim
	// A removal without an outcome records a claim.
	if splice.Outcome != coreagent.InboxOutcomeCanceled {
		pending := append(append([]llm.Message{}, claim.Pending...), removed...)
		return &InboxProjectionState{Queues: queues, Claim: InboxClaim{Pending: pending, Interrupted: claim.Interrupted}}, nil
	}
	discarded := map[llm.MessageID]bool{}
	for _, message := range removed {
		discarded[message.ID] = true
	}
	for _, message := range splice.Inserted {
		delete(discarded, message.ID)
	}
	keep := func(messages []llm.Message) []llm.Message {
		out := []llm.Message{}
		for _, message := range messages {
			if !discarded[message.ID] {
				out = append(out, message)
			}
		}
		return out
	}
	return &InboxProjectionState{Queues: queues, Claim: InboxClaim{Pending: keep(claim.Pending), Interrupted: keep(claim.Interrupted)}}, nil
}

func foldInboxSplice(state *InboxProjectionState, event session.SessionEvent) *InboxProjectionState {
	next, err := applyInboxSplice(state, event)
	if err != nil {
		panic(fmt.Errorf("invalid persisted inbox splice at session seq %d: %w", event.Seq, err))
	}
	return next
}

func validateInboxState(state *InboxProjectionState) error {
	if state == nil || state.Queues == nil {
		return errors.New("inbox: invalid state")
	}
	for _, list := range [][]llm.Message{state.Queues.NextTurn, state.Queues.NextStep, state.Claim.Pending, state.Claim.Interrupted} {
		if list == nil {
			return errors.New("inbox: invalid state")
		}
		for _, message := range list {
			if message.ID == "" {
				return errors.New("inbox: invalid state")
			}
		}
	}
	return nil
}

// InboxProjectionDefinition reconstructs the queues and claim settlement
// from the same validated splices (DSH `inboxProjectionDefinition`).
func InboxProjectionDefinition() sessionprojection.ProjectionDefinition[*InboxProjectionState] {
	return sessionprojection.ProjectionDefinition[*InboxProjectionState]{
		Key:          coreagent.InboxProjectionKey,
		StateSchema:  sessionprojection.DecodeJSONState(validateInboxState),
		StateVersion: 3,
		Init: func(session.SessionHeader, session.SessionLogOffset) *InboxProjectionState {
			return &InboxProjectionState{
				Queues: &coreagent.InboxState{NextTurn: []llm.Message{}, NextStep: []llm.Message{}},
				Claim:  InboxClaim{Pending: []llm.Message{}, Interrupted: []llm.Message{}},
			}
		},
		Apply: func(state *InboxProjectionState, event session.SessionEvent) *InboxProjectionState {
			switch event.Type {
			case coreagent.EventInboxSpliced:
				return foldInboxSplice(state, event)
			case session.EventStepStart:
				if len(state.Claim.Pending) == 0 {
					return state
				}
				return &InboxProjectionState{Queues: state.Queues, Claim: InboxClaim{Pending: []llm.Message{}, Interrupted: state.Claim.Interrupted}}
			case session.EventTurnEnd:
				claim := state.Claim
				if len(claim.Pending) == 0 && len(claim.Interrupted) == 0 {
					return state
				}
				data, _ := session.DecodeData[session.TurnEndData](event)
				interrupted := []llm.Message{}
				if data.Reason.Kind == session.TurnEndInterrupted {
					interrupted = claim.Pending
				}
				return &InboxProjectionState{Queues: state.Queues, Claim: InboxClaim{Pending: []llm.Message{}, Interrupted: interrupted}}
			case session.EventEndSeed:
				// A fork inherits its parent's queue, never a claim the parent's turn left unopened.
				claim := state.Claim
				data, _ := session.DecodeData[session.EndSeedData](event)
				if !data.Inherited || (len(claim.Pending) == 0 && len(claim.Interrupted) == 0) {
					return state
				}
				return &InboxProjectionState{Queues: state.Queues, Claim: InboxClaim{Pending: []llm.Message{}, Interrupted: []llm.Message{}}}
			default:
				// Other Session events leave the inbox unchanged.
				return state
			}
		},
		Wire: &sessionprojection.Wire[*InboxProjectionState]{
			ViewSchema: func(view any) error {
				queues, ok := view.(*coreagent.InboxState)
				if !ok || queues == nil {
					return errors.New("inbox: invalid view")
				}
				return validateInboxState(&InboxProjectionState{Queues: queues, Claim: InboxClaim{Pending: []llm.Message{}, Interrupted: []llm.Message{}}})
			},
			// The Session log stores losslessly serializable messages; reuse the
			// queue object for wire change detection.
			View: func(state *InboxProjectionState) any { return state.Queues },
		},
	}
}

// errStaleInboxSplice reports that a splice normalized against a projection the
// log has already left behind cannot be committed at its position. It is
// recomputed from the current state instead of entering the log.
var errStaleInboxSplice = errors.New("stale inbox splice")

// staleSpliceAttempts bounds the recomputation of a mutation refused by the
// commit-time validation. A refusal needs a second writer on the same Session,
// which the single driver this inbox belongs to never provides.
const staleSpliceAttempts = 8

// ReactLoopInbox is the driver-owned durable Inbox implementation used by
// ReactLoopAgent and focused provider tests.
type ReactLoopInbox struct {
	readState func() *InboxProjectionState
	session   *session.Session
	dispatch  *coreagent.AgentEventDispatch

	// mu serializes the read of the live projection with the append that
	// records the mutation. DSH normalizes a splice and appends it in one
	// synchronous step; here any goroutine may call the facade, and an event
	// normalized against a state the log has already left behind would land
	// invalid, making every later replay panic. It is never held across a
	// dispatch or a call back into the agent.
	mu sync.Mutex
	// claimDiscarded is whether Clear discarded the batch taken by the latest
	// Claim (guarded by mu).
	claimDiscarded bool
	// owner is the goroutine inside mu (0 outside). A listener that mutates the
	// inbox from inside a durable publication would otherwise deadlock on mu;
	// it is refused instead, like the Session's own reentrant append.
	owner atomic.Uint64
}

// errInboxReentrant refuses a mutation published from inside another one.
var errInboxReentrant = errors.New("agent inbox cannot reenter while another mutation is being published")

// lockInbox takes the inbox critical section, refusing the goroutine that is
// already inside it.
func (i *ReactLoopInbox) lockInbox() error {
	id := goroutineID()
	// A failed id parse (0) cannot be told apart from "no owner", so it is
	// treated as outside the section.
	if id != 0 && i.owner.Load() == id {
		return errInboxReentrant
	}
	i.mu.Lock()
	i.owner.Store(id)
	return nil
}

func (i *ReactLoopInbox) unlockInbox() {
	i.owner.Store(0)
	i.mu.Unlock()
}

// goroutineID returns the calling goroutine's id (reentrancy detection only).
func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	fields := bytes.Fields(buf[:n])
	if len(fields) < 2 {
		return 0
	}
	id, err := strconv.ParseUint(string(fields[1]), 10, 64)
	if err != nil {
		return 0
	}
	return id
}

var _ coreagent.Inbox = (*ReactLoopInbox)(nil)

// NewReactLoopInbox builds the inbox over the reader of the live Inbox
// projection state, the Session whose durable events store pending input,
// and the agent-scoped notifications for Inbox lifecycle events.
func NewReactLoopInbox(readState func() *InboxProjectionState, s *session.Session, dispatch *coreagent.AgentEventDispatch) *ReactLoopInbox {
	return &ReactLoopInbox{readState: readState, session: s, dispatch: dispatch}
}

// GuardInboxSplices installs the commit-time validation that keeps a splice the
// log cannot fold from ever entering it. The Session runs the veto while
// appends are serialized and before the candidate is committed, so the
// projection it reads is exactly the log prefix the candidate would land on; a
// refusal leaves the log, its last event and the pending surface untouched.
// The returned disposer removes the veto.
func (i *ReactLoopInbox) GuardInboxSplices() func() {
	return i.session.AddAppendVeto(func(_ *session.Session, event session.SessionEvent) error {
		if event.Type != coreagent.EventInboxSpliced {
			return nil
		}
		state := i.readState()
		if state == nil {
			return nil
		}
		if _, err := applyInboxSplice(state, event); err != nil {
			return fmt.Errorf("%w: %v", errStaleInboxSplice, err)
		}
		return nil
	})
}

// NextTurn are the prompts awaiting individual turns.
func (i *ReactLoopInbox) NextTurn() []llm.Message {
	return append([]llm.Message{}, i.readState().Queues.NextTurn...)
}

// NextStep is the input awaiting the next step boundary.
func (i *ReactLoopInbox) NextStep() []llm.Message {
	return append([]llm.Message{}, i.readState().Queues.NextStep...)
}

// ReturnClaims returns the batch claimed for an unopened step to the
// next-turn head when the turn ends before `step/start`, unless Clear
// discarded it. Call before `turn/end` settles the claim. An error means the
// Session refused the return; the claim stays settled by `turn/end`.
func (i *ReactLoopInbox) ReturnClaims() error {
	if err := i.lockInbox(); err != nil {
		return err
	}
	if i.claimDiscarded {
		i.unlockInbox()
		return nil
	}
	_, inserted, err := i.returnClaimLocked(false)
	i.unlockInbox()
	if err != nil {
		return err
	}
	i.emitInserted(inserted)
	return nil
}

// RestoreInterrupted returns the claim an interrupted turn left for an
// unopened step; a no-op after a completed turn.
func (i *ReactLoopInbox) RestoreInterrupted() error {
	if err := i.lockInbox(); err != nil {
		return err
	}
	_, inserted, err := i.returnClaimLocked(true)
	i.unlockInbox()
	if err != nil {
		return err
	}
	i.emitInserted(inserted)
	return nil
}

// returnClaimLocked prepends one claim list in order, skipping any occurrence
// already queued. The caller holds i.mu and publishes the emitted events.
func (i *ReactLoopInbox) returnClaimLocked(interrupted bool) ([]llm.Message, []llm.Message, error) {
	state := i.readState()
	claims := state.Claim.Pending
	if interrupted {
		claims = state.Claim.Interrupted
	}
	if len(claims) == 0 {
		return nil, nil, nil
	}
	queued := map[llm.MessageID]bool{}
	for _, message := range append(append([]llm.Message{}, state.Queues.NextTurn...), state.Queues.NextStep...) {
		queued[message.ID] = true
	}
	returned := []llm.Message{}
	for _, message := range claims {
		if !queued[message.ID] {
			returned = append(returned, message)
		}
	}
	return i.commitLocked(coreagent.NextTurn, 0, 0, returned, true)
}

// HasPending reports whether either pending-message list contains work.
func (i *ReactLoopInbox) HasPending() bool {
	queues := i.readState().Queues
	return len(queues.NextTurn) > 0 || len(queues.NextStep) > 0
}

// Clear durably cancels all pending input, clearing next-step before
// next-turn.
func (i *ReactLoopInbox) Clear() error {
	if err := i.lockInbox(); err != nil {
		return err
	}
	i.claimDiscarded = true
	stepRemoved, _, err := i.commitLocked(coreagent.NextStep, 0, infinity, nil, true)
	if err != nil {
		i.unlockInbox()
		return err
	}
	turnRemoved, _, err := i.commitLocked(coreagent.NextTurn, 0, infinity, nil, true)
	i.unlockInbox()
	i.emitRemoved(stepRemoved)
	i.emitRemoved(turnRemoved)
	return err
}

// Claim removes and returns the complete batch proposed for one step:
// next-step input followed by the queued turn when target is `next-turn`.
// turn is the turn that will own the claimed batch.
func (i *ReactLoopInbox) Claim(target coreagent.InboxTarget, turn int) ([]llm.Message, error) {
	// Both removals and the claim flag are one critical section: a concurrent
	// Cancel must not observe the claim half-applied.
	if err := i.lockInbox(); err != nil {
		return nil, err
	}
	i.claimDiscarded = false
	claimed, _, err := i.commitLocked(coreagent.NextStep, 0, infinity, nil, false)
	if err != nil {
		i.unlockInbox()
		return nil, err
	}
	if target == coreagent.NextTurn {
		head, _, err := i.commitLocked(coreagent.NextTurn, 0, 1, nil, false)
		if err != nil {
			i.unlockInbox()
			return nil, err
		}
		claimed = append(claimed, head...)
	}
	i.unlockInbox()
	for _, message := range claimed {
		i.dispatch.Emit(coreagent.EventInboxClaimed, coreagent.InboxClaimedPayload{Message: message, Turn: turn})
	}
	return claimed, nil
}

// Append appends one message to a pending list.
func (i *ReactLoopInbox) Append(target coreagent.InboxTarget, message llm.Message) error {
	_, err := i.mutate(target, infinity, 0, []llm.Message{message}, true)
	return err
}

// Prepend prepends one message to a pending list.
func (i *ReactLoopInbox) Prepend(target coreagent.InboxTarget, message llm.Message) error {
	_, err := i.mutate(target, 0, 0, []llm.Message{message}, true)
	return err
}

// Replace replaces one pending message in place; false when it is no longer
// pending.
func (i *ReactLoopInbox) Replace(messageID llm.MessageID, newMessage llm.Message) (bool, error) {
	if err := i.lockInbox(); err != nil {
		return false, err
	}
	target, index, ok := i.locateLocked(messageID)
	if !ok {
		i.unlockInbox()
		return false, nil
	}
	removed, inserted, err := i.commitLocked(target, index, 1, []llm.Message{newMessage}, true)
	i.unlockInbox()
	if err != nil {
		return false, err
	}
	i.emitRemoved(removed)
	i.emitInserted(inserted)
	return true, nil
}

// Remove removes one pending message; false when it is no longer pending.
func (i *ReactLoopInbox) Remove(messageID llm.MessageID) (bool, error) {
	if err := i.lockInbox(); err != nil {
		return false, err
	}
	target, index, ok := i.locateLocked(messageID)
	if !ok {
		i.unlockInbox()
		return false, nil
	}
	removed, inserted, err := i.commitLocked(target, index, 1, nil, true)
	i.unlockInbox()
	if err != nil {
		return false, err
	}
	i.emitRemoved(removed)
	i.emitInserted(inserted)
	return true, nil
}

// Splice applies standard splice semantics (a negative start counts from the
// end; math.MaxInt is DSH `Infinity`) and durably records the normalized
// result. It returns the removed messages.
func (i *ReactLoopInbox) Splice(target coreagent.InboxTarget, start, deleteCount int, inserted []llm.Message) ([]llm.Message, error) {
	return i.mutate(target, start, deleteCount, inserted, true)
}

// locateLocked finds one pending identity across both owned lists. The caller
// holds i.mu so the index cannot move before the mutation commits.
func (i *ReactLoopInbox) locateLocked(messageID llm.MessageID) (coreagent.InboxTarget, int, bool) {
	queues := i.readState().Queues
	for _, target := range []coreagent.InboxTarget{coreagent.NextTurn, coreagent.NextStep} {
		for index, message := range queue(queues, target) {
			if message.ID == messageID {
				return target, index, true
			}
		}
	}
	return "", 0, false
}

// mutate commits one normalized mutation and publishes its live events.
func (i *ReactLoopInbox) mutate(target coreagent.InboxTarget, start, deleteCount int, inserted []llm.Message, discardRemoved bool) ([]llm.Message, error) {
	if err := i.lockInbox(); err != nil {
		return nil, err
	}
	removed, logged, err := i.commitLocked(target, start, deleteCount, inserted, discardRemoved)
	i.unlockInbox()
	if err != nil {
		return nil, err
	}
	if discardRemoved {
		i.emitRemoved(removed)
	}
	i.emitInserted(logged)
	return removed, nil
}

// commitLocked normalizes one mutation against the live projection and appends
// its durable event; the caller holds i.mu. The event is validated before it is
// appended, so a splice that could not fold is refused instead of recorded, and
// one refused by the session's commit-time validation is recomputed against the
// state it now has.
func (i *ReactLoopInbox) commitLocked(target coreagent.InboxTarget, start, deleteCount int, inserted []llm.Message, discardRemoved bool) ([]llm.Message, []llm.Message, error) {
	for attempt := 0; ; attempt++ {
		queues := i.readState().Queues
		length := len(queue(queues, target))
		actualStart := min(start, length)
		if start < 0 {
			actualStart = max(length+start, 0)
		}
		actualDeleteCount := min(max(deleteCount, 0), length-actualStart)
		if actualDeleteCount == 0 && len(inserted) == 0 {
			return []llm.Message{}, nil, nil
		}
		splice := coreagent.InboxSplicedData{Target: target, Start: actualStart, Inserted: append([]llm.Message{}, inserted...)}
		if actualDeleteCount != 0 {
			count := actualDeleteCount
			splice.RemovedCount = &count
			if discardRemoved {
				splice.Outcome = coreagent.InboxOutcomeCanceled
			}
		}
		_, removed, err := spliceQueue(queues, splice, actualDeleteCount)
		if err != nil {
			return nil, nil, err
		}
		event, err := i.session.Append(coreagent.EventInboxSpliced, splice, nil)
		if err == nil {
			logged := splice.Inserted
			if decoded, decodeErr := session.DecodeData[coreagent.InboxSplicedData](event); decodeErr == nil {
				logged = decoded.Inserted
			}
			return removed, logged, nil
		}
		if !errors.Is(err, errStaleInboxSplice) || attempt+1 >= staleSpliceAttempts {
			return nil, nil, err
		}
	}
}

func (i *ReactLoopInbox) emitRemoved(removed []llm.Message) {
	for _, message := range removed {
		i.dispatch.Emit(coreagent.EventInboxDiscarded, coreagent.InboxDiscardedPayload{Message: message})
	}
}

func (i *ReactLoopInbox) emitInserted(inserted []llm.Message) {
	for _, message := range inserted {
		i.dispatch.Emit(coreagent.EventInboxInserted, coreagent.InboxInsertedPayload{Message: message})
	}
}

// infinity is DSH `Infinity` as a splice start (append at the end).
const infinity = math.MaxInt
