// Port of DSH packages/session/session-stats/src/projection.ts.
//
// The `sessionStats` projection unit: a pure fold of step boundaries,
// embedded streams, tool pairs, and assembled assistant messages into
// whole-log counts and wall times. `step/end` is the counted step event (the
// step lifecycle authority). Model time is `step/start` → `assistant/message`,
// first token is the first non-empty delta chunk and survives an in-step
// retry, decode spans first token → assembled message on steps that also
// report output tokens, and tool time pairs `tool/call` → `tool/result` by
// callId.

package sessionstats

import (
	"encoding/json"
	"errors"
	"maps"
	"math"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// OpenStep is the open step's boundary facts.
type OpenStep struct {
	Turn           int      `json:"turn"`
	Step           int      `json:"step"`
	StartTime      float64  `json:"startTime"`
	FirstTokenTime *float64 `json:"firstTokenTime"`
}

// SessionStatsState is the fold state: the totals plus the in-flight
// boundaries they accrue from. Plain JSON per the unit contract; states are
// immutable once returned.
type SessionStatsState struct {
	SessionStatsProjection
	// LastTurn is the turn of the last counted `step/end`; nil before the first.
	LastTurn *int `json:"lastTurn"`
	// OpenStep is nil outside a step or after its message assembled.
	OpenStep *OpenStep `json:"openStep"`
	// PendingCalls is dispatch times of tool calls whose result has not landed.
	PendingCalls map[string]float64 `json:"pendingCalls"`
}

func validateTotals(v SessionStatsProjection) error {
	for _, n := range []float64{v.LlmMs, v.ToolMs, v.TtftMs, v.DecodeMs, v.DecodeTokens} {
		if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return errors.New("invalid sessionStats figure")
		}
	}
	if v.Turns < 0 || v.Steps < 0 || v.TtftSteps < 0 {
		return errors.New("invalid sessionStats count")
	}
	return nil
}

func validateState(state *SessionStatsState) error {
	if state == nil || state.PendingCalls == nil {
		return errors.New("invalid sessionStats state")
	}
	if err := validateTotals(state.SessionStatsProjection); err != nil {
		return err
	}
	if state.LastTurn != nil && *state.LastTurn < 0 {
		return errors.New("invalid sessionStats lastTurn")
	}
	if open := state.OpenStep; open != nil {
		if open.Turn < 0 || open.Step < 0 || open.StartTime < 0 || (open.FirstTokenTime != nil && *open.FirstTokenTime < 0) {
			return errors.New("invalid sessionStats openStep")
		}
	}
	for _, at := range state.PendingCalls {
		if at < 0 {
			return errors.New("invalid sessionStats pending call")
		}
	}
	return nil
}

// usageOutputTokens reads provider-reported completion tokens, guarded the
// way the window fold guards node usage.
func usageOutputTokens(usage json.RawMessage) (float64, bool) {
	var object map[string]any
	if len(usage) == 0 || json.Unmarshal(usage, &object) != nil || object == nil {
		return 0, false
	}
	value, ok := object["outputTokens"].(float64)
	if !ok || math.IsInf(value, 0) || math.IsNaN(value) || value < 0 {
		return 0, false
	}
	return value, true
}

type streamData struct {
	Turn   int                         `json:"turn"`
	Step   int                         `json:"step"`
	Stream []llm.AssistantStreamRecord `json:"stream"`
	Usage  json.RawMessage             `json:"usage"`
}

func firstToken(stream []llm.AssistantStreamRecord) *float64 {
	if t, ok := llm.AssistantStreamFirstTokenTime(stream); ok {
		value := float64(t)
		return &value
	}
	return nil
}

func initState(session.SessionHeader, session.SessionLogOffset) *SessionStatsState {
	return &SessionStatsState{PendingCalls: map[string]float64{}}
}

func clone(state *SessionStatsState) *SessionStatsState {
	next := *state
	return &next
}

func applyStats(state *SessionStatsState, event session.SessionEvent) *SessionStatsState {
	// Every uninteresting event returns the same reference (identity gates the change feed).
	time := float64(event.Time)
	switch event.Type {
	case session.EventStepStart:
		data, err := session.DecodeData[session.StepData](event)
		if err != nil {
			return state
		}
		next := clone(state)
		next.OpenStep = &OpenStep{Turn: data.Turn, Step: data.Step, StartTime: time}
		return next
	case session.EventAssistantAttempt:
		open := state.OpenStep
		data, err := session.DecodeData[streamData](event)
		if err != nil || open == nil || open.Turn != data.Turn || open.Step != data.Step {
			return state
		}
		first := firstToken(data.Stream)
		if open.FirstTokenTime != nil || first == nil {
			return state
		}
		next := clone(state)
		step := *open
		step.FirstTokenTime = first
		next.OpenStep = &step
		return next
	case session.EventAssistantMessage:
		open := state.OpenStep
		data, err := session.DecodeData[streamData](event)
		if err != nil || open == nil || open.Turn != data.Turn || open.Step != data.Step {
			return state
		}
		first := open.FirstTokenTime
		if first == nil {
			first = firstToken(data.Stream)
		}
		// One assembled message per step: closing the boundary means a
		// defensive duplicate cannot accrue twice.
		next := clone(state)
		next.LlmMs += math.Max(0, time-open.StartTime)
		next.OpenStep = nil
		if first != nil {
			next.TtftMs += math.Max(0, *first-open.StartTime)
			next.TtftSteps++
			if outputTokens, ok := usageOutputTokens(data.Usage); ok {
				next.DecodeMs += math.Max(0, time-*first)
				next.DecodeTokens += outputTokens
			}
		}
		return next
	case session.EventToolCall:
		data, err := session.DecodeData[session.ToolCallData](event)
		if err != nil {
			return state
		}
		next := clone(state)
		next.PendingCalls = maps.Clone(state.PendingCalls)
		next.PendingCalls[string(data.CallID)] = time
		return next
	case session.EventToolResult:
		data, err := session.DecodeData[session.ToolResultData](event)
		if err != nil {
			return state
		}
		callID := string(data.Message.Source.CallID)
		dispatched, ok := state.PendingCalls[callID]
		if !ok {
			return state
		}
		next := clone(state)
		next.PendingCalls = maps.Clone(state.PendingCalls)
		delete(next.PendingCalls, callID)
		next.ToolMs += math.Max(0, time-dispatched)
		return next
	case session.EventStepEnd:
		data, err := session.DecodeData[session.StepData](event)
		if err != nil {
			return state
		}
		next := clone(state)
		if state.LastTurn == nil || *state.LastTurn != data.Turn {
			next.Turns++
		}
		next.Steps++
		turn := data.Turn
		next.LastTurn = &turn
		next.OpenStep = nil
		return next
	case session.EventTurnEnd:
		// A call whose result never landed belongs to a cancelled or failed
		// turn; drop the leftovers instead of growing persisted state forever.
		if len(state.PendingCalls) == 0 {
			return state
		}
		next := clone(state)
		next.PendingCalls = map[string]float64{}
		return next
	}
	return state
}

// SessionStatsProjectionDefinition is the `sessionStats` unit registered on
// `sessionProjections`.
var SessionStatsProjectionDefinition = sp.ProjectionDefinition[*SessionStatsState]{
	Key:          "sessionStats",
	StateVersion: 1,
	StateSchema:  sp.DecodeJSONState(validateState),
	Init:         initState,
	Apply:        applyStats,
	Wire: &sp.Wire[*SessionStatsState]{
		ViewSchema: func(view any) error {
			value, ok := view.(*SessionStatsProjection)
			if !ok || value == nil {
				return errors.New("invalid sessionStats view")
			}
			return validateTotals(*value)
		},
		// A fresh object per call, as DSH: every state change publishes.
		View: func(state *SessionStatsState) any {
			view := state.SessionStatsProjection
			return &view
		},
		NoSummary: true,
	},
}
