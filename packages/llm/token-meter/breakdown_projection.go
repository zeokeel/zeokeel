// Port of DSH packages/llm/token-meter/src/breakdown-projection.ts.
//
// Heuristic composition of the current retained surface, independent of route
// image pricing and provider usage. The state keeps the surviving system
// prompts and one running surface total; every other node is priced only as a
// delta, so state size follows the system prompts, not the message count.

package tokenmeter

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// SystemNode is one surviving `system/message` node and its heuristic price.
type SystemNode struct {
	Seq    session.SessionSeq `json:"seq"`
	Tokens int                `json:"tokens"`
}

// BreakdownClaim is the shadow price armed by the `compaction/summary` or
// `compaction/prune` event immediately before a replacement: the replaced
// range, its heuristic price, and the surviving system prompts inside it.
type BreakdownClaim struct {
	Start      session.SessionSeq   `json:"start"`
	End        session.SessionSeq   `json:"end"`
	Tokens     int                  `json:"tokens"`
	SystemSeqs []session.SessionSeq `json:"systemSeqs"`
}

// ContextBreakdownState is the breakdown unit's plain-JSON checkpoint:
// surviving system prices, the surface total, and an armed claim.
type ContextBreakdownState struct {
	Systems       []SystemNode               `json:"systems"`
	SurfaceTokens int                        `json:"surfaceTokens"`
	Claim         *BreakdownClaim            `json:"claim,omitempty"`
	Breakdown     ContextBreakdownProjection `json:"breakdown"`
}

// contextBreakdownStateSchema validates a persisted contextBreakdown row.
func contextBreakdownStateSchema(raw json.RawMessage) (*ContextBreakdownState, error) {
	fields, err := strictObject(raw, "systems", "surfaceTokens", "claim", "breakdown")
	if err != nil {
		return nil, err
	}
	state := &ContextBreakdownState{Systems: []SystemNode{}}
	var rawSystems []json.RawMessage
	if err := json.Unmarshal(fields["systems"], &rawSystems); err != nil {
		return nil, errors.New("systems must be an array")
	}
	for _, entry := range rawSystems {
		systemFields, err := strictObject(entry, "seq", "tokens")
		if err != nil {
			return nil, fmt.Errorf("systems: %w", err)
		}
		seq, err := nullableSeq(systemFields["seq"], "systems.seq")
		if err != nil || seq == nil {
			return nil, errors.New("systems.seq must be a non-negative safe integer")
		}
		tokens, err := nonNegativeInteger(systemFields["tokens"], "systems.tokens")
		if err != nil {
			return nil, err
		}
		state.Systems = append(state.Systems, SystemNode{Seq: *seq, Tokens: tokens})
	}
	if state.SurfaceTokens, err = nonNegativeInteger(fields["surfaceTokens"], "surfaceTokens"); err != nil {
		return nil, err
	}
	if claim, ok := fields["claim"]; ok && claim != nil {
		claimFields, err := strictObject(claim, "start", "end", "tokens", "systemSeqs")
		if err != nil {
			return nil, fmt.Errorf("claim: %w", err)
		}
		value := &BreakdownClaim{}
		start, err := nonNegativeInteger(claimFields["start"], "claim.start")
		if err != nil {
			return nil, err
		}
		end, err := nonNegativeInteger(claimFields["end"], "claim.end")
		if err != nil {
			return nil, err
		}
		tokens, err := nonNegativeInteger(claimFields["tokens"], "claim.tokens")
		if err != nil {
			return nil, err
		}
		value.Start, value.End, value.Tokens = session.SessionSeq(start), session.SessionSeq(end), tokens
		var seqs []float64
		if err := json.Unmarshal(claimFields["systemSeqs"], &seqs); err != nil {
			return nil, errors.New("claim.systemSeqs must be an array of seqs")
		}
		for _, seq := range seqs {
			if seq < 0 || seq != float64(int64(seq)) {
				return nil, errors.New("claim.systemSeqs must be an array of seqs")
			}
			value.SystemSeqs = append(value.SystemSeqs, session.SessionSeq(seq))
		}
		state.Claim = value
	}
	breakdownFields, err := strictObject(fields["breakdown"], "systemTokens", "toolsTokens", "messageTokens")
	if err != nil {
		return nil, fmt.Errorf("breakdown: %w", err)
	}
	for _, target := range []struct {
		key   string
		value *int
	}{
		{"systemTokens", &state.Breakdown.SystemTokens},
		{"toolsTokens", &state.Breakdown.ToolsTokens},
		{"messageTokens", &state.Breakdown.MessageTokens},
	} {
		number, err := nonNegativeInteger(breakdownFields[target.key], "breakdown."+target.key)
		if err != nil {
			return nil, err
		}
		*target.value = number
	}
	return state, nil
}

// surfaceTotals is the system prompts and surface total after one surface event.
type surfaceTotals struct {
	Systems       []SystemNode
	SurfaceTokens int
}

// placeSurfaceEvent places one surface event's priced node.
func placeSurfaceEvent(state *ContextBreakdownState, claim *BreakdownClaim, event session.SessionEvent, tokens int) (surfaceTotals, error) {
	op := event.SurfaceOp
	node := SystemNode{Seq: event.Seq, Tokens: tokens}
	isSystem := event.Type == session.EventSystemMessage
	if op == nil || !op.Replace {
		systems := state.Systems
		if isSystem {
			systems = append(append([]SystemNode{}, state.Systems...), node)
		}
		return surfaceTotals{Systems: systems, SurfaceTokens: state.SurfaceTokens + tokens}, nil
	}
	if claim != nil {
		if claim.Start != op.StartSeq || claim.End != op.EndSeq {
			return surfaceTotals{}, &ShadowPriceContradiction{Message: fmt.Sprintf(
				"context breakdown: replace at seq %d over range %d-%d has no adjacent shadow price (armed claim covers %d-%d)",
				event.Seq, op.StartSeq, op.EndSeq, claim.Start, claim.End,
			)}
		}
		if isSystem {
			return surfaceTotals{}, &ShadowPriceContradiction{Message: fmt.Sprintf(
				"context breakdown: replace at seq %d puts a system message in place of a metered range; its order among the surviving system prompts is unknown",
				event.Seq,
			)}
		}
		shadowed := map[session.SessionSeq]bool{}
		for _, seq := range claim.SystemSeqs {
			shadowed[seq] = true
		}
		systems := make([]SystemNode, 0, len(state.Systems))
		for _, system := range state.Systems {
			if !shadowed[system.Seq] {
				systems = append(systems, system)
			}
		}
		return surfaceTotals{Systems: systems, SurfaceTokens: state.SurfaceTokens + tokens - claim.Tokens}, nil
	}
	index := -1
	if op.StartSeq == op.EndSeq {
		for candidate, system := range state.Systems {
			if system.Seq == op.StartSeq {
				index = candidate
				break
			}
		}
	}
	if index < 0 {
		// Bounded state cannot price an unmetered non-system range, so it folds
		// at zero delta; current producers meter every such replacement.
		return surfaceTotals{Systems: state.Systems, SurfaceTokens: state.SurfaceTokens}, nil
	}
	replaced := state.Systems[index]
	systems := append([]SystemNode{}, state.Systems...)
	if isSystem {
		systems[index] = node
	} else {
		systems = append(systems[:index], systems[index+1:]...)
	}
	return surfaceTotals{Systems: systems, SurfaceTokens: state.SurfaceTokens + tokens - replaced.Tokens}, nil
}

// withTotals publishes totals, keeping the previous breakdown value when its
// figures are unchanged.
func withTotals(state *ContextBreakdownState, totals surfaceTotals) *ContextBreakdownState {
	surfaceTokens := max(totals.SurfaceTokens, 0)
	systemTokens := 0
	for _, system := range totals.Systems {
		systemTokens += system.Tokens
	}
	messageTokens := max(surfaceTokens-systemTokens, 0)
	breakdown := state.Breakdown
	if systemTokens != breakdown.SystemTokens || messageTokens != breakdown.MessageTokens {
		breakdown = ContextBreakdownProjection{
			SystemTokens:  systemTokens,
			ToolsTokens:   breakdown.ToolsTokens,
			MessageTokens: messageTokens,
		}
	}
	return &ContextBreakdownState{
		Systems:       totals.Systems,
		SurfaceTokens: surfaceTokens,
		Breakdown:     breakdown,
	}
}

// withoutClaim drops an armed claim; the state is returned unchanged when none
// is armed.
func withoutClaim(state *ContextBreakdownState) *ContextBreakdownState {
	if state.Claim == nil {
		return state
	}
	next := *state
	next.Claim = nil
	return &next
}

// ContextBreakdownProjectionDefinition is the context-composition unit: every
// surviving system message counts as system tokens, all other visible prices
// are messages. Appends add their price; a replacement subtracts the shadow
// price of the adjacent `compaction/summary` or `compaction/prune` event,
// whose `shadowedSeqs` also name the system prompts it removes, and a
// system-prompt rewrite subtracts the retained price of the node it replaces.
var ContextBreakdownProjectionDefinition = sp.ProjectionDefinition[*ContextBreakdownState]{
	Key:          KeyContextBreakdown,
	StateVersion: 7,
	StateSchema:  contextBreakdownStateSchema,
	Init: func(session.SessionHeader, session.SessionLogOffset) *ContextBreakdownState {
		return &ContextBreakdownState{Systems: []SystemNode{}}
	},
	Apply: func(state *ContextBreakdownState, event session.SessionEvent) *ContextBreakdownState {
		if state == nil {
			state = &ContextBreakdownState{Systems: []SystemNode{}}
		}
		if event.Type == compaction.EventSummary || event.Type == compaction.EventPrune {
			data, err := session.DecodeData[breakdownShadowPriceData](event)
			if err != nil {
				return state
			}
			shadowed := map[session.SessionSeq]bool{}
			for _, seq := range data.ShadowedSeqs {
				shadowed[seq] = true
			}
			claim := &BreakdownClaim{
				Start:  data.ShadowedRange.Start,
				End:    data.ShadowedRange.End,
				Tokens: int(data.ShadowedTokenCount),
			}
			for _, system := range state.Systems {
				if shadowed[system.Seq] {
					claim.SystemSeqs = append(claim.SystemSeqs, system.Seq)
				}
			}
			next := *state
			next.Claim = claim
			return &next
		}
		// A claim prices only the event immediately after its metering event.
		unclaimed := withoutClaim(state)
		if event.Type == session.EventRequestHeader {
			header, err := decodeHeaderValue(dataMember(event, "header"))
			if err != nil {
				return unclaimed
			}
			canonical := session.CanonicalHeader(header)
			toolsTokens := EstimateToolsTokens(&canonical)
			if toolsTokens == unclaimed.Breakdown.ToolsTokens {
				return unclaimed
			}
			next := *unclaimed
			next.Breakdown = unclaimed.Breakdown
			next.Breakdown.ToolsTokens = toolsTokens
			return &next
		}
		if !session.IsSurfaceEvent(event) {
			return unclaimed
		}
		tokens := 0
		if message := session.DeriveEventMessage(event, nil); message != nil {
			tokens = EstimateMessage(*message)
		}
		totals, err := placeSurfaceEvent(unclaimed, state.Claim, event, tokens)
		if err != nil {
			// DSH throws out of the projection drive. The throw aborts the
			// drive for this event (the session contains and logs it, exactly
			// like DSH's contained `session/event` observers) and every later
			// snapshot() read reports the same error through the registry's
			// fold error channel.
			panic(err)
		}
		return withTotals(unclaimed, totals)
	},
	Wire: &sp.Wire[*ContextBreakdownState]{
		ViewSchema: func(value any) error {
			if _, ok := value.(ContextBreakdownProjection); !ok {
				return errors.New("contextBreakdown view must be a ContextBreakdownProjection")
			}
			return nil
		},
		View:      func(state *ContextBreakdownState) any { return state.Breakdown },
		NoSummary: true,
	},
}

// breakdownShadowPriceData is the shared `{shadowedRange, shadowedSeqs,
// shadowedTokenCount}` subset of the compaction shadow-price events.
type breakdownShadowPriceData struct {
	ShadowedRange      compaction.ShadowedRange `json:"shadowedRange"`
	ShadowedSeqs       []session.SessionSeq     `json:"shadowedSeqs"`
	ShadowedTokenCount float64                  `json:"shadowedTokenCount"`
}
