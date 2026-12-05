// Port of DSH packages/experimental/forge-session/src/projection.ts.
//
// The `forgeChangeRequests` projection: a pure fold of shell results, program
// shell dispatches, and binding records into one Session's change request
// bindings with the registered command rules.

package forgesession

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// shellTools are the tools whose calls run shell commands with a string
// `command` argument.
var shellTools = map[string]bool{"bash": true, "pwsh": true}

// emptyState is the fold's initial state (DSH `EMPTY`).
var emptyState = &ForgeChangeRequestsState{
	Pending:  []PendingCommand{},
	Bindings: []BindingState{},
	Pushes:   []PushedBranch{},
}

// bindingURL is `^https?:\/\/\S+$`.
var bindingURL = regexp.MustCompile(`^https?://\S+$`)

// bindingRecord decodes and validates one binding record's payload.
func bindingRecord(event session.SessionEvent) (BindingRecord, bool) {
	var payload struct {
		Action string `json:"action"`
		URL    string `json:"url"`
	}
	if err := event.DecodeData(&payload); err != nil {
		return BindingRecord{}, false
	}
	switch BindingRecordAction(payload.Action) {
	case ActionTrack, ActionDismiss, ActionDiscover, ActionReference:
	default:
		return BindingRecord{}, false
	}
	if !bindingURL.MatchString(payload.URL) {
		return BindingRecord{}, false
	}
	return BindingRecord{Action: BindingRecordAction(payload.Action), URL: payload.URL}, true
}

// ForgeChangeRequestsProjection is the `forgeChangeRequests` unit for one rule
// set, with the client view its Session summary carries.
func ForgeChangeRequestsProjection(rules CommandRules) sp.ProjectionDefinition[*ForgeChangeRequestsState] {
	return sp.ProjectionDefinition[*ForgeChangeRequestsState]{
		Key:          "forgeChangeRequests",
		StateVersion: int(rules.Version),
		StateSchema:  decodeStateStrict,
		Init: func(session.SessionHeader, session.SessionLogOffset) *ForgeChangeRequestsState {
			return emptyState
		},
		Apply: func(state *ForgeChangeRequestsState, event session.SessionEvent) *ForgeChangeRequestsState {
			switch event.Type {
			case session.EventToolCall:
				return applyCall(state, event, rules)
			case session.EventToolResult:
				return applyResult(state, event, rules)
			case toolregistryptc.EventPtcDispatch:
				return applyDispatch(state, event, rules)
			case session.EventTurnEnd:
				if len(state.Pending) == 0 {
					return state
				}
				next := *state
				next.Pending = []PendingCommand{}
				return &next
			default:
				return applyRecord(state, event)
			}
		},
		Wire: &sp.Wire[*ForgeChangeRequestsState]{
			ViewSchema: validateBindings,
			View:       func(state *ForgeChangeRequestsState) any { return state.Bindings },
		},
	}
}

// decodeStateStrict validates persisted state before it seeds a fold.
func decodeStateStrict(raw json.RawMessage) (*ForgeChangeRequestsState, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var state struct {
		Pending  []PendingCommand `json:"pending"`
		Bindings []BindingState   `json:"bindings"`
		Pushes   []struct {
			Remote string  `json:"remote"`
			Branch string  `json:"branch"`
			Seq    float64 `json:"seq"`
		} `json:"pushes"`
	}
	if err := decoder.Decode(&state); err != nil {
		return nil, err
	}
	if state.Pending == nil || state.Bindings == nil || state.Pushes == nil {
		return nil, errors.New("invalid forgeChangeRequests state")
	}
	next := &ForgeChangeRequestsState{Pending: state.Pending, Bindings: state.Bindings}
	for _, push := range state.Pushes {
		if push.Seq < 0 || push.Seq != float64(int64(push.Seq)) || push.Seq > float64(1<<53-1) {
			return nil, errors.New("invalid forgeChangeRequests push sequence")
		}
		next.Pushes = append(next.Pushes, PushedBranch{Remote: push.Remote, Branch: push.Branch, Seq: session.SessionSeq(push.Seq)})
	}
	if next.Pushes == nil {
		next.Pushes = []PushedBranch{}
	}
	return next, nil
}

// validateBindings validates the client view before it leaves the host.
func validateBindings(view any) error {
	bindings, ok := view.([]BindingState)
	if !ok {
		return errors.New("invalid forgeChangeRequests view")
	}
	for _, binding := range bindings {
		switch binding.Origin {
		case OriginCreated, OriginReferenced, OriginDiscovered, OriginTracked:
		default:
			return fmt.Errorf("invalid forgeChangeRequests binding origin %q", binding.Origin)
		}
	}
	return nil
}

// applyCall records one shell call whose command the rules recognize.
func applyCall(state *ForgeChangeRequestsState, event session.SessionEvent, rules CommandRules) *ForgeChangeRequestsState {
	call, err := session.DecodeData[session.ToolCallData](event)
	if err != nil || !shellTools[call.Name] || !rules.Hint.MatchString(call.Arguments) {
		return state
	}
	command := commandOf(call.Arguments)
	if command == nil {
		return state
	}
	evidence := rules.Evidence(*command)
	if evidence == nil {
		return state
	}
	next := *state
	next.Pending = append(append([]PendingCommand{}, state.Pending...), PendingCommand{
		CallID: string(call.CallID),
		URLs:   originString(evidence.URLs),
		Pushes: evidence.Pushes,
		Named:  evidence.Named,
		Rules:  evidence.Rules,
	})
	return &next
}

// applyResult settles the pending call a result answers.
func applyResult(state *ForgeChangeRequestsState, event session.SessionEvent, rules CommandRules) *ForgeChangeRequestsState {
	result, err := session.DecodeData[session.ToolResultData](event)
	if err != nil {
		return state
	}
	callID := string(result.Message.ToolCallID)
	index := -1
	for position, entry := range state.Pending {
		if entry.CallID == callID {
			index = position
			break
		}
	}
	if index < 0 {
		return state
	}
	pending := state.Pending[index]
	next := *state
	next.Pending = append(append([]PendingCommand{}, state.Pending[:index]...), state.Pending[index+1:]...)
	if result.Message.IsError != nil && *result.Message.IsError {
		return &next
	}
	return settle(&next, evidenceOf(pending), llm.ExtractTextContent(result.Message.Content, llm.ExtractTextOptions{Separator: "\n"}), event.Seq, rules)
}

// applyDispatch settles a shell call inside a program.
func applyDispatch(state *ForgeChangeRequestsState, event session.SessionEvent, rules CommandRules) *ForgeChangeRequestsState {
	dispatch, err := session.DecodeData[toolregistryptc.PtcDispatchEventData](event)
	if err != nil || !shellTools[dispatch.Name] || dispatch.IsError {
		return state
	}
	var arguments any
	if len(dispatch.Arguments) > 0 {
		if json.Unmarshal(dispatch.Arguments, &arguments) != nil {
			return state
		}
	}
	command := commandIn(arguments)
	if command == nil || !rules.Hint.MatchString(*command) {
		return state
	}
	evidence := rules.Evidence(*command)
	if evidence == nil {
		return state
	}
	return settle(state, *evidence, llm.ExtractTextContent(dispatch.Content, llm.ExtractTextOptions{Separator: "\n"}), event.Seq, rules)
}

// evidenceOf converts a pending entry back to its evidence.
func evidenceOf(pending PendingCommand) CommandEvidence {
	evidence := CommandEvidence{Pushes: pending.Pushes, Named: pending.Named, Rules: pending.Rules}
	if pending.URLs != nil {
		origin := BindingOrigin(*pending.URLs)
		evidence.URLs = &origin
	}
	return evidence
}

// settle binds the URLs and records the pushes one successful shell result
// carries; the input state is returned when nothing changes.
func settle(state *ForgeChangeRequestsState, evidence CommandEvidence, text string, seq session.SessionSeq, rules CommandRules) *ForgeChangeRequestsState {
	bindings := state.Bindings
	if evidence.URLs != nil {
		urls := append(append([]string{}, evidence.Named...), rules.Printed(text, evidence)...)
		bindings = bindAll(state.Bindings, urls, *evidence.URLs)
	}
	pushes := state.Pushes
	if evidence.Pushes {
		pushes = recordPushes(state.Pushes, pushedBranches(text), seq)
	}
	if sameBindings(bindings, state.Bindings) && samePushes(pushes, state.Pushes) {
		return state
	}
	next := *state
	next.Bindings = bindings
	next.Pushes = pushes
	return &next
}

// applyRecord applies one binding record.
func applyRecord(state *ForgeChangeRequestsState, event session.SessionEvent) *ForgeChangeRequestsState {
	record, ok := session.PluginRecordOf(event)
	if !ok || record.Type != BINDING_RECORD {
		return state
	}
	parsed, ok := bindingRecord(event)
	if !ok {
		return state
	}
	index := -1
	for position, binding := range state.Bindings {
		if sameChangeRequestURL(binding.URL, parsed.URL) {
			index = position
			break
		}
	}
	switch parsed.Action {
	case ActionReference:
		if index < 0 {
			next := *state
			next.Bindings = bindAll(state.Bindings, []string{parsed.URL}, OriginReferenced)
			return &next
		}
		return state
	case ActionDiscover:
		if index < 0 {
			next := *state
			next.Bindings = bindAll(state.Bindings, []string{parsed.URL}, OriginDiscovered)
			return &next
		}
		return state
	case ActionTrack:
		if index < 0 {
			next := *state
			next.Bindings = bindAll(state.Bindings, []string{parsed.URL}, OriginTracked)
			return &next
		}
		if state.Bindings[index].Dismissed {
			next := *state
			next.Bindings = replaceBinding(state.Bindings, index, BindingState{URL: state.Bindings[index].URL, Origin: state.Bindings[index].Origin})
			return &next
		}
		return state
	case ActionDismiss:
		if index >= 0 && !state.Bindings[index].Dismissed {
			next := *state
			next.Bindings = replaceBinding(state.Bindings, index, BindingState{URL: state.Bindings[index].URL, Origin: state.Bindings[index].Origin, Dismissed: true})
			return &next
		}
		return state
	}
	return state
}

// bindAll appends each URL not already bound; the input slice is returned when
// nothing is new.
func bindAll(bindings []BindingState, urls []string, origin BindingOrigin) []BindingState {
	next := bindings
	for _, url := range urls {
		bound := false
		for _, binding := range next {
			if sameChangeRequestURL(binding.URL, url) {
				bound = true
				break
			}
		}
		if bound {
			continue
		}
		copied := append(append([]BindingState{}, next...), BindingState{URL: url, Origin: origin})
		next = copied
	}
	return next
}

// replaceBinding replaces one entry, copying the slice.
func replaceBinding(bindings []BindingState, index int, value BindingState) []BindingState {
	next := append([]BindingState{}, bindings...)
	next[index] = value
	return next
}

// recordPushes moves each reported branch to the end with the reporting event's
// sequence number.
func recordPushes(pushes []PushedBranch, pushed []PushedRef, seq session.SessionSeq) []PushedBranch {
	if len(pushed) == 0 {
		return pushes
	}
	kept := []PushedBranch{}
	for _, entry := range pushes {
		reported := false
		for _, ref := range pushed {
			if ref.Remote == entry.Remote && ref.Branch == entry.Branch {
				reported = true
				break
			}
		}
		if !reported {
			kept = append(kept, entry)
		}
	}
	for _, ref := range pushed {
		kept = append(kept, PushedBranch{Remote: ref.Remote, Branch: ref.Branch, Seq: seq})
	}
	return kept
}

// sameBindings compares two binding slices by value.
func sameBindings(left, right []BindingState) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// samePushes compares two push slices by value.
func samePushes(left, right []PushedBranch) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// originString converts a binding origin to its JSON string form.
func originString(origin *BindingOrigin) *string {
	if origin == nil {
		return nil
	}
	value := string(*origin)
	return &value
}
