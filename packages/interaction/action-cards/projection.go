// Port of DSH packages/interaction/action-cards/src/projection.ts.
//
// Recover cards from `action-card` blocks in answers, and decisions from
// `action-cards/decision` events and earlier plugin records.

package actioncards

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ProjectionKey is the Session projection key.
const ProjectionKey = "actionCards"

// StateVersion is the fold state version.
const StateVersion = 4

// EventDecision is the Session event a decision is recorded as.
const EventDecision = "action-cards/decision"

// legacyDecisionRecord is the plugin record that held decisions before the
// event existed.
const legacyDecisionRecord = "plugin:action-cards/decision"

// ActionCardState is the fold state; View is also the Client wire value.
type ActionCardState struct {
	// InheritedEventCount is the fork-inherited prefix length; inherited
	// events create no proposals or decisions.
	InheritedEventCount session.SessionLogOffset `json:"inheritedEventCount"`
	// Offers is false in a subagent Session.
	Offers bool `json:"offers"`
	// View is shared by every state the fold derives without changing cards,
	// so the wire view keeps its identity across internal-only changes.
	View *ActionCardView `json:"view"`
	// AdmittedTurn is the turn of the latest admitted proposal.
	AdmittedTurn *int `json:"admittedTurn"`
	// PendingStatus are decisions not yet reported to the model, by card id,
	// with the seq of their record.
	PendingStatus map[string]session.SessionSeq `json:"pendingStatus"`
}

// InitState is the fold's initial state for a Session.
func InitState(header session.SessionHeader, inheritedEventCount session.SessionLogOffset) *ActionCardState {
	return &ActionCardState{
		InheritedEventCount: inheritedEventCount, Offers: header.Origin != session.OriginSubagent,
		View:          &ActionCardView{Proposals: map[string]ActionCardProposal{}, Decisions: map[string]ActionCardDecision{}},
		PendingStatus: map[string]session.SessionSeq{},
	}
}

// WireView is the Client view of a state (the same View value).
func WireView(state *ActionCardState) *ActionCardView { return state.View }

// DecodeState validates a persisted fold state (DSH `stateSchema`): every
// field is required, `admittedTurn` may be null, and the view's proposals
// and decisions must parse.
func DecodeState(raw json.RawMessage) (*ActionCardState, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for _, key := range []string{"inheritedEventCount", "offers", "view", "admittedTurn", "pendingStatus"} {
		if _, ok := fields[key]; !ok {
			return nil, fmt.Errorf("actionCards state: %s is required", key)
		}
	}
	var state ActionCardState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	if state.PendingStatus == nil {
		return nil, errors.New("actionCards state: pendingStatus must be an object")
	}
	if err := validateView(state.View); err != nil {
		return nil, err
	}
	return &state, nil
}

// validateView checks a wire view (DSH `viewSchema`).
func validateView(value any) error {
	view, ok := value.(*ActionCardView)
	if !ok || view == nil || view.Proposals == nil || view.Decisions == nil {
		return errors.New("actionCards view: proposals and decisions are required")
	}
	for id, proposal := range view.Proposals {
		if proposal.CardID == "" || proposal.Action == "" || proposal.Title == "" || proposal.Brief == "" || !isObject(proposal.Details) {
			return fmt.Errorf("actionCards view: invalid proposal %q", id)
		}
	}
	for id, decision := range view.Decisions {
		if decision.CardID == "" || decision.Action == "" || decision.Phase == "" || (decision.Data != nil && !isObject(decision.Data)) {
			return fmt.Errorf("actionCards view: invalid decision %q", id)
		}
	}
	return nil
}

func (s *ActionCardState) clone() *ActionCardState {
	next := *s
	return &next
}

// isObject reports whether raw is a JSON object.
func isObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var object map[string]json.RawMessage
	return json.Unmarshal(trimmed, &object) == nil
}

func stringField(fields map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := fields[key]
	if !ok {
		return "", false
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

// cardFields parses one `action-card` block; blank titles and briefs, and
// malformed model JSON, create no card.
func cardFields(text string) (action, title, brief string, details json.RawMessage, ok bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &fields) != nil || fields == nil {
		return "", "", "", nil, false
	}
	action, okAction := stringField(fields, "action")
	title, okTitle := stringField(fields, "title")
	brief, okBrief := stringField(fields, "brief")
	title, brief = strings.TrimSpace(title), strings.TrimSpace(brief)
	details = fields["details"]
	if !okAction || action == "" || !okTitle || title == "" || !okBrief || brief == "" || !isObject(details) {
		return "", "", "", nil, false
	}
	return action, title, brief, compact(details), true
}

func compact(raw json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return raw
	}
	return buf.Bytes()
}

// cardFieldsOf returns the fields of the first valid `action-card` block in
// an answer's text blocks; reasoning is not read.
func cardFieldsOf(message llm.Message) (action, title, brief string, details json.RawMessage, ok bool) {
	for _, block := range message.Content {
		if block.Type != llm.BlockText {
			continue
		}
		for _, fence := range ActionCardFences(block.Text) {
			if action, title, brief, details, ok = cardFields(fence); ok {
				return
			}
		}
	}
	return "", "", "", nil, false
}

// parseDecision validates a recorded decision (a strict object).
func parseDecision(raw json.RawMessage) (ActionCardDecision, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return ActionCardDecision{}, false
	}
	for key := range fields {
		switch key {
		case "cardId", "action", "phase", "data":
		default:
			return ActionCardDecision{}, false
		}
	}
	cardID, okID := stringField(fields, "cardId")
	action, okAction := stringField(fields, "action")
	phase, okPhase := stringField(fields, "phase")
	if !okID || cardID == "" || !okAction || action == "" || !okPhase || phase == "" {
		return ActionCardDecision{}, false
	}
	decision := ActionCardDecision{CardID: ActionCardId(cardID), Action: action, Phase: phase}
	if data, ok := fields["data"]; ok {
		if !isObject(data) {
			return ActionCardDecision{}, false
		}
		decision.Data = compact(data)
	}
	return decision, true
}

func rawOf(value sf.Value) (json.RawMessage, bool) {
	raw, err := sf.MarshalJS(value)
	return raw, err == nil
}

// decided folds one recorded decision; a malformed payload is skipped.
func decided(state *ActionCardState, data sf.Value, seq session.SessionSeq) *ActionCardState {
	raw, ok := rawOf(data)
	if !ok {
		return state
	}
	decision, ok := parseDecision(raw)
	if !ok {
		return state
	}
	next := state.clone()
	decisions := make(map[string]ActionCardDecision, len(state.View.Decisions)+1)
	for k, v := range state.View.Decisions {
		decisions[k] = v
	}
	decisions[string(decision.CardID)] = decision
	pending := make(map[string]session.SessionSeq, len(state.PendingStatus)+1)
	for k, v := range state.PendingStatus {
		pending[k] = v
	}
	pending[string(decision.CardID)] = seq
	next.View = &ActionCardView{Proposals: state.View.Proposals, Decisions: decisions}
	next.PendingStatus = pending
	return next
}

// sourceThrough reads `through` from an `action-cards` message source.
func sourceThrough(source llm.MessageSource) (session.SessionSeq, bool) {
	if source.Kind != "action-cards" {
		return 0, false
	}
	var raw struct {
		Through *session.SessionSeq `json:"through"`
	}
	if json.Unmarshal(source.Raw, &raw) != nil || raw.Through == nil {
		return 0, false
	}
	return *raw.Through, true
}

// ApplyEvent is the full-Session fold. The first valid `action-card` block in
// a turn's answer text becomes the card, named by the id of its assistant
// message. Later blocks of that turn create no card. Interrupted answers,
// subagent Sessions and events inherited by a forked Session create no
// proposals. It returns state itself when the event changes nothing.
func ApplyEvent(state *ActionCardState, event session.SessionEvent) *ActionCardState {
	if session.SessionLogOffset(event.Seq) < state.InheritedEventCount {
		return state
	}
	switch event.Type {
	case session.EventUserMessage:
		var message llm.Message
		if event.DecodeData(&message) != nil {
			return state
		}
		through, ok := sourceThrough(message.Source)
		if !ok {
			return state
		}
		pending := map[string]session.SessionSeq{}
		for k, seq := range state.PendingStatus {
			if seq > through {
				pending[k] = seq
			}
		}
		next := state.clone()
		next.PendingStatus = pending
		return next
	case session.EventAssistantMessage:
		var data session.AssistantMessageData
		if event.DecodeData(&data) != nil {
			return state
		}
		if !state.Offers || data.Interrupted || (state.AdmittedTurn != nil && *state.AdmittedTurn == data.Turn) {
			return state
		}
		action, title, brief, details, ok := cardFieldsOf(data.Message)
		if !ok {
			return state
		}
		cardID := ActionCardId(data.Message.ID)
		proposals := make(map[string]ActionCardProposal, len(state.View.Proposals)+1)
		for k, v := range state.View.Proposals {
			proposals[k] = v
		}
		proposals[string(cardID)] = ActionCardProposal{CardID: cardID, Turn: data.Turn, Action: action, Title: title, Brief: brief, Details: details}
		turn := data.Turn
		next := state.clone()
		next.AdmittedTurn = &turn
		next.View = &ActionCardView{Proposals: proposals, Decisions: state.View.Decisions}
		return next
	case EventDecision:
		return decided(state, event.Data, event.Seq)
	default:
		// Decisions written before the event existed are ignorable plugin records.
		if record, ok := session.PluginRecordOf(event); ok && string(record.Type) == legacyDecisionRecord {
			return decided(state, record.Data, event.Seq)
		}
		return state
	}
}
