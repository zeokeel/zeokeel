// Port of DSH packages/core/session/src/repair.ts.
//
// Pending tool-result recovery shared by failed live steps, interrupted logs,
// and fork seeds. Tail repair preserves closed steps and supplies only missing
// tool results and lifecycle boundaries, with cause-specific retry guidance.

package session

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ToolNotStarted is the recovery code for an assistant tool request that never
// reached a recorded call start.
const ToolNotStarted = "TOOL_NOT_STARTED"

// ToolOutcomeUnknown is the recovery code for a recorded tool call whose
// completed outcome was not durably recorded.
const ToolOutcomeUnknown = "TOOL_OUTCOME_UNKNOWN"

// OpenTurnCloseCause says why an open tail turn is closed with synthetic
// events: "interrupted" (crash recovery) or "forked" (fork seed).
type OpenTurnCloseCause string

// Close causes.
const (
	CloseInterrupted OpenTurnCloseCause = "interrupted"
	CloseForked      OpenTurnCloseCause = "forked"
)

var closerText = map[OpenTurnCloseCause]struct{ started, notStarted string }{
	CloseInterrupted: {
		started:    "The tool call was interrupted after it was recorded, but no result was durably recorded. Its outcome is unknown. Decide whether to retry from the tool semantics: retry only if the operation is read-only or idempotent; if it may have side effects, first verify external state or ask the user. Do not retry blindly.",
		notStarted: "The tool call was interrupted before the Harness recorded it as started. Retry it if it is still needed.",
	},
	CloseForked: {
		started:    "The history inherited by this branch records this tool call starting but does not include its result. The parent session may have completed it after the fork point. Decide whether to retry from the tool semantics: retry only if the operation is read-only or idempotent; if it may have side effects, first verify external state or ask the user. Do not retry blindly.",
		notStarted: "The history inherited by this branch has no record of this tool call starting. The parent session may have executed it after the fork point. Decide whether to retry from the tool semantics: retry only if the operation is read-only or idempotent; if it may have side effects, first verify external state or ask the user. Do not retry blindly.",
	},
}

func intField(v sf.Value, key string) int {
	n, _ := sf.AsNumber(get(v, key))
	return int(n)
}

// OpenTurnClosers returns deterministic synthetic events that close an open
// tail turn: unmatched calls receive error results first, followed by an open
// `step/end` and a cause-specific `turn/end`. Sequences continue the log and
// timestamps reuse the last real event. A balanced or empty log returns none.
func OpenTurnClosers(events []SessionEvent, cause OpenTurnCloseCause) []SessionEvent {
	openTurn, openStep := -1, -1
	recovery := NewToolCallRecovery(cause)
	for _, event := range events {
		recovery.Observe(event)
		switch event.Type {
		case EventTurnStart:
			openTurn = intField(event.Data, "turn")
			openStep = -1
		case EventTurnEnd:
			openTurn, openStep = -1, -1
		case EventStepStart:
			openStep = intField(event.Data, "step")
		case EventStepEnd:
			openStep = -1
		}
	}
	if openTurn < 0 || len(events) == 0 {
		return []SessionEvent{}
	}
	last := events[len(events)-1]
	closers := recovery.Results()
	seq := int(last.Seq) + len(closers) + 1
	t := last.Time
	if openStep >= 0 {
		closers = append(closers, SessionEvent{Type: EventStepEnd, Seq: SessionSeq(seq), Time: t,
			Data: sf.NewObject("turn", float64(openTurn), "step", float64(openStep))})
		seq++
	}
	closers = append(closers, SessionEvent{Type: EventTurnEnd, Seq: SessionSeq(seq), Time: t,
		Data: sf.NewObject("turn", float64(openTurn), "reason", sf.NewObject("kind", string(cause)))})
	return closers
}

type pendingCall struct {
	callID  string
	turn    int
	step    int
	callSeq *SessionSeq
}

// ToolCallRecovery tracks unanswered assistant tool requests from one
// Session's committed events. Observe from the start of the owned step or
// replay prefix, and recover before its step closes.
type ToolCallRecovery struct {
	cause   OpenTurnCloseCause
	pending []*pendingCall // insertion (transcript) order
	index   map[string]*pendingCall
	last    *SessionEvent
}

// NewToolCallRecovery creates a recovery; cause "" defaults to interrupted.
func NewToolCallRecovery(cause OpenTurnCloseCause) *ToolCallRecovery {
	if cause == "" {
		cause = CloseInterrupted
	}
	return &ToolCallRecovery{cause: cause, index: map[string]*pendingCall{}}
}

func (r *ToolCallRecovery) clear() {
	r.pending = nil
	r.index = map[string]*pendingCall{}
}

// Observe consumes the next committed event; closed steps and turn
// boundaries discard pending requests.
func (r *ToolCallRecovery) Observe(event SessionEvent) {
	last := SessionEvent{Seq: event.Seq, Time: event.Time}
	r.last = &last
	switch event.Type {
	case EventTurnStart, EventTurnEnd, EventStepEnd:
		r.clear()
	case EventAssistantMessage:
		content, _ := isArray(get(get(event.Data, "message"), "content"))
		for _, block := range content {
			if get(block, "type") != "tool-call" {
				continue
			}
			id, _ := isString(get(block, "id"))
			call := &pendingCall{callID: id, turn: intField(event.Data, "turn"), step: intField(event.Data, "step")}
			if existing, ok := r.index[id]; ok {
				// Map.set on an existing key keeps its position.
				*existing = *call
				continue
			}
			r.index[id] = call
			r.pending = append(r.pending, call)
		}
	case EventToolCall:
		id, _ := isString(get(event.Data, "callId"))
		if entry, ok := r.index[id]; ok {
			seq := event.Seq
			entry.callSeq = &seq
		}
	case EventToolResult:
		id, _ := isString(get(get(get(event.Data, "message"), "source"), "callId"))
		entry, ok := r.index[id]
		if IsAppendSurfaceEvent(event) && ok && entry.turn == intField(event.Data, "turn") && entry.step == intField(event.Data, "step") {
			delete(r.index, id)
			for i, call := range r.pending {
				if call == entry {
					r.pending = append(r.pending[:i:i], r.pending[i+1:]...)
					break
				}
			}
		}
	}
}

// Results builds conservative error results in assistant order without
// changing tracked state. Sequences follow the latest observed event and
// timestamps reuse its time.
func (r *ToolCallRecovery) Results() []SessionEvent {
	results := []SessionEvent{}
	if r.last == nil {
		return results
	}
	seq := int(r.last.Seq) + 1
	t := r.last.Time
	text := closerText[r.cause]
	for _, call := range r.pending {
		started := call.callSeq != nil
		body := text.notStarted
		errorValue := sf.NewObject("name", "ToolNotStartedError", "code", ToolNotStarted)
		if started {
			body = text.started
			errorValue = sf.NewObject("name", "ToolOutcomeUnknownError", "code", ToolOutcomeUnknown)
		}
		message := sf.NewObject(
			"id", fmt.Sprintf("%s-tool-result-%s-%d", r.cause, call.callID, seq),
			"role", llm.RoleTool,
			"toolCallId", call.callID,
			"isError", true,
			"source", sf.NewObject("kind", "tool", "callId", call.callID),
			"content", []sf.Value{sf.NewObject("type", "text", "text", body)},
		)
		event := SessionEvent{
			Type: EventToolResult, Seq: SessionSeq(seq), Time: t,
			Data:      sf.NewObject("turn", float64(call.turn), "step", float64(call.step), "message", message, "error", errorValue),
			SurfaceOp: &SurfaceOp{},
		}
		if started {
			event.SourceEventSeqs = []SessionSeq{*call.callSeq}
		}
		// DSH spells this record {type, seq, time, data, surfaceOp, sourceEventSeqs?}.
		raw := sf.NewObject("type", event.Type, "seq", float64(event.Seq), "time", float64(event.Time), "data", event.Data, "surfaceOp", "append")
		if started {
			raw.Set("sourceEventSeqs", seqValues(event.SourceEventSeqs))
		}
		event.raw = raw
		results = append(results, event)
		seq++
	}
	return results
}

// InterruptedTurnClosers is the crash-recovery entry point: synthetic
// `interrupted` closers that balance a persisted log whose tail turn was
// interrupted.
func InterruptedTurnClosers(events []SessionEvent) []SessionEvent {
	return OpenTurnClosers(events, CloseInterrupted)
}
