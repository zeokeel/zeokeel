// Ports of DSH packages/experimental/forge-session/tests/projection.spec.ts:
// the `forgeChangeRequests` fold over committed events. Events are built
// directly (the projection only ever sees committed events), which keeps the
// unit test independent of the Session store's event validation.

package forgesession

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
)

// testRules is the compiled rule set of the projection tests.
func testRules() CommandRules { return compileRules([]*ForgeCommandRule{ghCommands()}) }

// foldEvents folds events with the projection for one rule set.
func foldEvents(rules CommandRules, events []session.SessionEvent) *ForgeChangeRequestsState {
	definition := ForgeChangeRequestsProjection(rules)
	state := definition.Init(session.SessionHeader{}, 0)
	for _, event := range events {
		state = definition.Apply(state, event)
	}
	return state
}

// value converts a plain Go value to the order-preserving JSON value a
// committed event carries.
func value(raw any) any {
	converted, ok := session.ToJSONValue(raw)
	if !ok {
		panic("test event data is not JSON")
	}
	return converted
}

// shellCallEvent builds one committed `tool/call` event.
func shellCallEvent(seq int, callID, command string) session.SessionEvent {
	return session.SessionEvent{
		Type: session.EventToolCall,
		Seq:  session.SessionSeq(seq),
		Data: value(map[string]any{"turn": 1, "step": 1, "callId": callID, "name": "bash", "arguments": `{"command":` + jsonString(command) + `}`}),
	}
}

// shellResultEvent builds one committed `tool/result` event.
func shellResultEvent(seq int, callID, output string, isError bool) session.SessionEvent {
	return session.SessionEvent{
		Type: session.EventToolResult,
		Seq:  session.SessionSeq(seq),
		Data: value(map[string]any{
			"turn": 1, "step": 1,
			"message": map[string]any{
				"role": "tool", "toolCallId": callID, "isError": isError,
				"content": []any{map[string]any{"type": "text", "text": output}},
			},
		}),
	}
}

// dispatchEvent builds one committed `tool/ptc-dispatch` event.
func dispatchEvent(seq int, name string, arguments any, output string, isError bool) session.SessionEvent {
	return session.SessionEvent{
		Type: toolregistryptc.EventPtcDispatch,
		Seq:  session.SessionSeq(seq),
		Data: value(map[string]any{
			"rootCallId": "program", "parentCallId": "program", "subCallId": "program:ptc:1",
			"name": name, "arguments": arguments, "isError": isError,
			"content": []any{map[string]any{"type": "text", "text": output}},
		}),
	}
}

// recordEvent builds one committed binding record.
func recordEvent(seq int, action BindingRecordAction, url string) session.SessionEvent {
	return session.SessionEvent{
		Type:      BINDING_RECORD,
		Seq:       session.SessionSeq(seq),
		Ignorable: true,
		Data:      value(map[string]any{"action": string(action), "url": url}),
	}
}

// projectionShellTurn returns the events of one completed shell call.
func projectionShellTurn(callID, command, output string, startSeq int) []session.SessionEvent {
	return []session.SessionEvent{
		shellCallEvent(startSeq, callID, command),
		shellResultEvent(startSeq+1, callID, output, false),
	}
}

func pullURL(number int) string {
	return "https://fake.test/octo/demo/pull/" + itoa(number)
}

func created(number int) string {
	return pullURL(number) + "\n[stderr]\nCreating pull request for feat into main in octo/demo\n"
}

func pushOutput(branch string) string {
	return "branch '" + branch + "' set up to track 'origin/" + branch + "'.\n[stderr]\nremote: \n" +
		"remote: Create a pull request for '" + branch + "' on Fake by visiting:\n" +
		"remote:      https://fake.test/octo/demo/pull/new/" + branch + "\nremote: \n" +
		"To fake.test:octo/demo.git\n * [new branch]      " + branch + " -> " + branch
}

func TestStartsEmptyAndKeepsTheStateReferenceForUnrelatedEvents(t *testing.T) {
	rules := testRules()
	state := foldEvents(rules, concat(
		projectionShellTurn("list", "ls", "README.md", 1),
	))
	if len(state.Pending) != 0 || len(state.Bindings) != 0 || len(state.Pushes) != 0 {
		t.Fatalf("state %+v", state)
	}
	for _, event := range concat(projectionShellTurn("list", "ls", "README.md", 1), []session.SessionEvent{
		recordEvent(3, "bogus", pullURL(2)),
		recordEvent(4, ActionTrack, "not a url"),
	}) {
		if next := rules.ApplyForTest(state, event); next != state {
			t.Fatalf("%s changed the state", event.Type)
		}
	}
}

// ApplyForTest folds one event through the projection without a Session.
func (rules CommandRules) ApplyForTest(state *ForgeChangeRequestsState, event session.SessionEvent) *ForgeChangeRequestsState {
	return ForgeChangeRequestsProjection(rules).Apply(state, event)
}

func TestBindsEveryPullRequestURLAreateResultPrintsOnce(t *testing.T) {
	state := foldEvents(testRules(), concat(
		projectionShellTurn("create", "gh pr create --fill", created(1)+pullURL(1)+"/files\n"+pullURL(2), 1),
		projectionShellTurn("again", "gh pr create --fill", replaceScheme(created(1)), 3),
	))
	want := []BindingState{
		{URL: pullURL(1), Origin: OriginCreated},
		{URL: pullURL(2), Origin: OriginCreated},
	}
	sameJSON(t, "bindings", state.Bindings, want)
}

func replaceScheme(text string) string {
	return "http" + text[len("https"):]
}

func TestBindsNothingFromFailedExecutionsOrOtherCommands(t *testing.T) {
	events := []session.SessionEvent{
		shellCallEvent(1, "failed", "gh pr create --fill"),
		shellResultEvent(2, "failed", created(1), true),
		shellCallEvent(3, "list", "gh pr list --json url"),
		shellResultEvent(4, "list", pullURL(2), false),
	}
	state := foldEvents(testRules(), events)
	sameJSON(t, "state", state, &ForgeChangeRequestsState{Pending: []PendingCommand{}, Bindings: []BindingState{}, Pushes: []PushedBranch{}})
}

func TestReadsEvidenceOnlyFromTextBlocks(t *testing.T) {
	rules := testRules()
	events := []session.SessionEvent{
		shellCallEvent(1, "create", "gh pr create --fill"),
		{Type: session.EventToolResult, Seq: 2, Data: value(map[string]any{
			"turn": 1, "step": 1,
			"message": map[string]any{
				"role": "tool", "toolCallId": "create", "isError": false,
				"content": []any{
					map[string]any{"type": "reasoning", "text": pullURL(9)},
					map[string]any{"type": "text", "text": pullURL(6)},
				},
			},
		})},
	}
	state := foldEvents(rules, events)
	sameJSON(t, "bindings", state.Bindings, []BindingState{{URL: pullURL(6), Origin: OriginCreated}})
	// A call without a string command names nothing.
	empty := ForgeChangeRequestsProjection(rules).Init(session.SessionHeader{}, 0)
	call := shellCallEvent(1, "create", "gh pr create --fill")
	call.Data = value(map[string]any{"turn": 1, "step": 1, "callId": "create", "name": "bash", "arguments": `{"cmd":"gh pr create"}`})
	if next := ForgeChangeRequestsProjection(rules).Apply(empty, call); next != empty {
		t.Fatal("call without a command changed the state")
	}
}

func TestRecordsPushedBranchesWithTheReportingSequenceAndMovesRepeatsLast(t *testing.T) {
	state := foldEvents(testRules(), concat(
		projectionShellTurn("one", "git push -u origin feat", pushOutput("feat"), 1),
		projectionShellTurn("two", "git push -u origin other", pushOutput("other"), 3),
		projectionShellTurn("three", "git push", pushOutput("feat"), 5),
	))
	sameJSON(t, "pushes", state.Pushes, []PushedBranch{
		{Remote: "fake.test:octo/demo.git", Branch: "other", Seq: 4},
		{Remote: "fake.test:octo/demo.git", Branch: "feat", Seq: 6},
	})
}

func TestReadsBothKindsOfEvidenceFromOneCommand(t *testing.T) {
	state := foldEvents(testRules(), concat(
		projectionShellTurn("both", "git push -u origin feat && gh pr create --fill", pushOutput("feat")+"\n"+pullURL(3), 1),
		projectionShellTurn("create", "gh pr create --fill", pushOutput("ignored"), 3),
		projectionShellTurn("push", "git push", pullURL(9), 5),
	))
	sameJSON(t, "bindings", state.Bindings, []BindingState{{URL: pullURL(3), Origin: OriginCreated}})
	branches := []string{}
	for _, push := range state.Pushes {
		branches = append(branches, push.Branch)
	}
	sameJSON(t, "branches", branches, []string{"feat"})
}

func TestBindsTheChangeRequestAViewEditOrCheckoutNamesOrPrints(t *testing.T) {
	state := foldEvents(testRules(), concat(
		projectionShellTurn("view", "gh pr view 7", "title:\tAdd it\nurl:\t"+pullURL(7)+"\n--\nStacked on "+pullURL(8), 1),
		projectionShellTurn("json", "gh pr view 6 --json number,url,body", `{"number":6,"url":"`+pullURL(6)+`","body":"see `+pullURL(8)+`"}`, 3),
		projectionShellTurn("checkout", "gh pr checkout "+pullURL(5), "Switched to branch 'feat'", 5),
		projectionShellTurn("edit", "gh pr edit 4 --add-label bug", pullURL(4)+"\n", 7),
	))
	sameJSON(t, "bindings", state.Bindings, []BindingState{
		{URL: pullURL(7), Origin: OriginReferenced},
		{URL: pullURL(6), Origin: OriginReferenced},
		{URL: pullURL(5), Origin: OriginReferenced},
		{URL: pullURL(4), Origin: OriginReferenced},
	})
}

func TestBindsANumberedPullRequestInAnExplicitHostRepository(t *testing.T) {
	state := foldEvents(testRules(), projectionShellTurn("view",
		"gh pr view 5960 --repo fake.test/octo/demo --json number,title,body 2>&1 | head -200",
		`{"number":5960,"title":"Change","body":"See #5961"}`, 1))
	sameJSON(t, "bindings", state.Bindings, []BindingState{{URL: pullURL(5960), Origin: OriginReferenced}})
}

func TestFoldsOnlyTheFirstResultOfACallAndDropsCallsWithoutResults(t *testing.T) {
	rules := testRules()
	events := projectionShellTurn("create", "gh pr create --fill", created(1), 1)
	state := foldEvents(rules, events)
	replayed := shellResultEvent(100, "create", pullURL(2), false)
	if next := rules.ApplyForTest(state, replayed); next != state {
		t.Fatal("a repeated result changed the state")
	}
	open := foldEvents(rules, append(events, shellCallEvent(3, "orphan", "git push")))
	sameJSON(t, "pending", open.Pending, []PendingCommand{{CallID: "orphan", Pushes: true, Named: []string{}, Rules: []string{}}})
	closed := rules.ApplyForTest(open, session.SessionEvent{Type: session.EventStepEnd, Seq: 4, Data: value(map[string]any{"turn": 1, "step": 1})})
	closed = rules.ApplyForTest(closed, session.SessionEvent{Type: session.EventTurnEnd, Seq: 5, Data: value(map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}})})
	if len(closed.Pending) != 0 {
		t.Fatalf("pending %+v", closed.Pending)
	}
}

func TestAppliesDiscoverTrackAndDismissRecordsByURLIdentity(t *testing.T) {
	rules := testRules()
	state := foldEvents(rules, projectionShellTurn("create", "gh pr create --fill", created(1), 1))
	seq := 3
	record := func(action BindingRecordAction, url string) *ForgeChangeRequestsState {
		state = rules.ApplyForTest(state, recordEvent(seq, action, url))
		seq++
		return state
	}
	discovered := record(ActionDiscover, pullURL(2))
	again := record(ActionDiscover, upperUpper(pullURL(2)))
	if again != discovered {
		t.Fatal("a repeated discovery changed the state")
	}
	tracked := record(ActionTrack, pullURL(1))
	if tracked != discovered {
		t.Fatal("tracking a visible binding changed the state")
	}
	if bindings := record(ActionDismiss, pullURL(1)+"/").Bindings; !bindings[0].Dismissed || bindings[0].Origin != OriginCreated {
		t.Fatalf("dismiss %+v", bindings[0])
	}
	if bindings := record(ActionDismiss, pullURL(1)).Bindings; !bindings[0].Dismissed {
		t.Fatal("dismiss did not keep the mark")
	}
	if bindings := record(ActionDiscover, pullURL(1)).Bindings; !bindings[0].Dismissed {
		t.Fatal("discovery restored a dismissed binding")
	}
	if bindings := record(ActionTrack, pullURL(1)).Bindings; bindings[0].Dismissed || bindings[0].Origin != OriginCreated {
		t.Fatalf("track restored %+v", bindings[0])
	}
	if bindings := record(ActionDismiss, pullURL(7)).Bindings; len(bindings) != 2 {
		t.Fatalf("dismiss of an unbound URL %+v", bindings)
	}
	sameJSON(t, "final", record(ActionTrack, pullURL(5)).Bindings, []BindingState{
		{URL: pullURL(1), Origin: OriginCreated},
		{URL: pullURL(2), Origin: OriginDiscovered},
		{URL: pullURL(5), Origin: OriginTracked},
	})
}

func upperUpper(url string) string {
	return "HTTPS" + url[len("https"):]
}

func TestBindsShellCallsInsideAProgram(t *testing.T) {
	events := []session.SessionEvent{
		dispatchEvent(1, "bash", map[string]any{"command": "gh pr create --fill", "description": "Run it"}, created(1), false),
		dispatchEvent(2, "bash", map[string]any{"command": "gh pr view 7"}, "title:\tAdd it\nurl:\t"+pullURL(7)+"\n--\nStacked on "+pullURL(8), false),
		dispatchEvent(3, "pwsh", map[string]any{"command": "gh pr edit 4 --add-label bug"}, pullURL(4)+"\n", false),
		dispatchEvent(4, "bash", map[string]any{"command": "gh pr checkout " + pullURL(5)}, "Switched to branch 'feat'", false),
		dispatchEvent(5, "bash", map[string]any{"command": "gh pr view 6 --repo fake.test/octo/demo --json number"}, `{"number":6}`, false),
		dispatchEvent(6, "bash", map[string]any{"command": "gh pr view 3 --repo octo/demo --json number,url"}, `{"number":3,"url":"`+pullURL(3)+`"}`, false),
	}
	state := foldEvents(testRules(), events)
	sameJSON(t, "bindings", state.Bindings, []BindingState{
		{URL: pullURL(1), Origin: OriginCreated},
		{URL: pullURL(7), Origin: OriginReferenced},
		{URL: pullURL(4), Origin: OriginReferenced},
		{URL: pullURL(5), Origin: OriginReferenced},
		{URL: pullURL(6), Origin: OriginReferenced},
		{URL: pullURL(3), Origin: OriginReferenced},
	})
	if len(state.Pushes) != 0 {
		t.Fatalf("pushes %+v", state.Pushes)
	}
}

func TestRecordsBranchesAProgramPushesWithTheDispatchSequence(t *testing.T) {
	state := foldEvents(testRules(), []session.SessionEvent{
		dispatchEvent(1, "bash", map[string]any{"command": "git push -u origin feat"}, pushOutput("feat"), false),
		dispatchEvent(2, "bash", map[string]any{"command": "git push -u origin other"}, pushOutput("other"), false),
	})
	sameJSON(t, "pushes", state.Pushes, []PushedBranch{
		{Remote: "fake.test:octo/demo.git", Branch: "feat", Seq: 1},
		{Remote: "fake.test:octo/demo.git", Branch: "other", Seq: 2},
	})
}

func TestKeepsTheStateReferenceForProgramDispatchesWithoutEvidence(t *testing.T) {
	rules := testRules()
	empty := ForgeChangeRequestsProjection(rules).Init(session.SessionHeader{}, 0)
	state := foldEvents(rules, []session.SessionEvent{
		dispatchEvent(1, "bash", map[string]any{"command": "gh pr create --fill"}, created(1), true),
		dispatchEvent(2, "bash", map[string]any{"command": "git push"}, pushOutput("feat"), true),
		dispatchEvent(3, "read", map[string]any{"command": "gh pr create --fill"}, created(2), false),
		dispatchEvent(4, "bash", map[string]any{"command": "ls"}, pullURL(3), false),
		dispatchEvent(5, "bash", map[string]any{"command": "gh pr list --json url"}, pullURL(3), false),
		dispatchEvent(6, "bash", map[string]any{"command": "gh pr view 9 --repo octo/demo --json number"}, `{"number":9}`, false),
		dispatchEvent(7, "bash", map[string]any{"cmd": "gh pr create"}, created(4), false),
		dispatchEvent(8, "bash", "gh pr create", created(4), false),
		dispatchEvent(9, "bash", nil, created(4), false),
	})
	sameJSON(t, "state", state, empty)
	for _, event := range []session.SessionEvent{
		dispatchEvent(1, "bash", map[string]any{"command": "gh pr create --fill"}, created(1), true),
	} {
		if next := rules.ApplyForTest(state, event); next != state {
			t.Fatal("failed dispatch changed the state")
		}
	}
}

func TestKeepsADismissedBindingHiddenWhenAProgramReferencesItAgain(t *testing.T) {
	rules := testRules()
	state := foldEvents(rules, concat(
		[]session.SessionEvent{dispatchEvent(1, "bash", map[string]any{"command": "gh pr view " + pullURL(1)}, "url:\t"+pullURL(1), false)},
		[]session.SessionEvent{recordEvent(2, ActionDismiss, pullURL(1))},
	))
	dismissed := foldEvents(rules, []session.SessionEvent{
		recordEvent(1, ActionReference, pullURL(1)),
		recordEvent(2, ActionDismiss, pullURL(1)),
	})
	sameJSON(t, "hidden", dismissed.Bindings, []BindingState{{URL: pullURL(1), Origin: OriginReferenced, Dismissed: true}})
	after := rules.ApplyForTest(dismissed, dispatchEvent(3, "bash", map[string]any{"command": "gh pr view " + pullURL(1)}, "url:\t"+pullURL(1), false))
	if after != dismissed {
		t.Fatal("a program reference restored a dismissed binding")
	}
	_ = state
}

func TestRoundTripsStateThroughJSONAndRejectsMalformedState(t *testing.T) {
	state := foldEvents(testRules(), concat(
		projectionShellTurn("push", "git push", pushOutput("feat"), 1),
		[]session.SessionEvent{recordEvent(3, ActionTrack, pullURL(1))},
	))
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := ForgeChangeRequestsProjection(testRules()).StateSchema(encoded)
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "round trip", decoded, state)
	if _, err := ForgeChangeRequestsProjection(testRules()).StateSchema(json.RawMessage(`{"pending":[],"bindings":[],"pushes":[{"remote":"r","branch":"b","seq":-1}]}`)); err == nil {
		t.Fatal("accepted a negative sequence")
	}
	if _, err := ForgeChangeRequestsProjection(testRules()).StateSchema(json.RawMessage(`{"pending":[],"bindings":[],"pushes":[],"extra":true}`)); err == nil {
		t.Fatal("accepted an extra member")
	}
}

func TestReplaysConfirmedReferencesWithoutRestoringHiddenBindings(t *testing.T) {
	state := foldEvents(testRules(), []session.SessionEvent{
		recordEvent(1, ActionReference, pullURL(9)),
		recordEvent(2, ActionDismiss, pullURL(9)),
		recordEvent(3, ActionReference, pullURL(9)),
	})
	sameJSON(t, "bindings", state.Bindings, []BindingState{{URL: pullURL(9), Origin: OriginReferenced, Dismissed: true}})
}

// concat joins event lists.
func concat(lists ...[]session.SessionEvent) []session.SessionEvent {
	out := []session.SessionEvent{}
	for _, list := range lists {
		out = append(out, list...)
	}
	return out
}
