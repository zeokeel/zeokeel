// Ports the pure-spec cases of the DSH subagent suite that have no host
// dependency: names, depth, descriptor folding, the two projections, the
// catalog fold, assistant-output selection, continuation messages, control
// failures, capacity/locking, and the out-of-process helpers.

package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func newTestSession(t *testing.T) *session.Session {
	t.Helper()
	s, err := session.NewSession("session-test", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// appendEvent appends one event with the given JSON payload.
func appendEvent(t *testing.T, s *session.Session, eventType string, payload any) session.SessionEvent {
	t.Helper()
	event, err := s.Append(eventType, payload, nil)
	if err != nil {
		t.Fatalf("append %s: %v", eventType, err)
	}
	return event
}

func TestIsAgentName(t *testing.T) {
	valid := []string{"a", "agent-1", "reviewer", "a2345678901234567890123456789012"}
	for _, name := range valid {
		if !IsAgentName(name) {
			t.Fatalf("expected %q valid", name)
		}
	}
	invalid := []string{"", "lead", "Lead", "1agent", "-agent", "agent_1", "a23456789012345678901234567890123",
		"0f8fad5b-d9cb-469f-a165-70867728950e"}
	for _, name := range invalid {
		if IsAgentName(name) {
			t.Fatalf("expected %q invalid", name)
		}
	}
}

func TestAgentPaths(t *testing.T) {
	root := ""
	child := JoinAgentPath(&root, "reviewer")
	if child == nil || *child != "reviewer" {
		t.Fatalf("root child path = %v", child)
	}
	grandchild := JoinAgentPath(child, "checker")
	if grandchild == nil || *grandchild != "reviewer/checker" {
		t.Fatalf("grandchild path = %v", grandchild)
	}
	if JoinAgentPath(nil, "checker") != nil {
		t.Fatal("an unnamed ancestor must produce no path")
	}
	if AgentAddress(&root, "id") != ROOT_AGENT_NAME {
		t.Fatal("the root's address is lead")
	}
	if AgentAddress(child, "id") != "reviewer" {
		t.Fatal("a named child's address is its path")
	}
	if AgentAddress(nil, "session-1") != "session-1" {
		t.Fatal("an unnamed member's address is its Session id")
	}
	if ParentAgentPath("reviewer/checker") != "reviewer" {
		t.Fatal("parent path of a grandchild")
	}
	if ParentAgentPath("reviewer") != "" {
		t.Fatal("parent path of a direct child is the root")
	}
}

func TestSiblingNameReservations(t *testing.T) {
	parent := &stubAgent{id: "session-parent"}
	reservations := &SiblingNameReservations{}
	first, err := reservations.Reserve(parent, map[string]struct{}{}, "")
	if err != nil || first.Name != "agent-1" {
		t.Fatalf("first default name = %q, err %v", first.Name, err)
	}
	second, err := reservations.Reserve(parent, map[string]struct{}{}, "")
	if err != nil || second.Name != "agent-2" {
		t.Fatalf("second default name = %q, err %v", second.Name, err)
	}
	if _, err := reservations.Reserve(parent, map[string]struct{}{}, "agent-1"); err == nil ||
		!strings.Contains(err.Error(), "already used") {
		t.Fatalf("duplicate in-flight name = %v", err)
	}
	if _, err := reservations.Reserve(parent, map[string]struct{}{}, "lead"); err == nil ||
		!strings.Contains(err.Error(), "is invalid") {
		t.Fatalf("reserved root name = %v", err)
	}
	if _, err := reservations.Reserve(parent, map[string]struct{}{"taken": {}}, "taken"); err == nil {
		t.Fatal("a committed name must be refused")
	}
	first.Release()
	third, err := reservations.Reserve(parent, map[string]struct{}{}, "")
	if err != nil || third.Name != "agent-1" {
		t.Fatalf("released name must be reusable: %q, %v", third.Name, err)
	}
}

func TestDescriptorRoundTrip(t *testing.T) {
	descriptor := SnapshotSubagentDescriptor(ContinuableDescriptorInput{
		Mode: DescriptorContinuable, Provider: "spawn", Label: "review the diff",
	})
	if descriptor.Version != SUBAGENT_DESCRIPTOR_VERSION || descriptor.Mode != DescriptorContinuable {
		t.Fatalf("snapshot = %+v", descriptor)
	}
	event := session.SessionEvent{Type: EventDescriptor, Seq: 3, Data: toJSONValue(t, descriptor)}
	folded, err := FoldSubagentDescriptor([]session.SessionEvent{event})
	if err != nil {
		t.Fatal(err)
	}
	if folded == nil || folded.Provider != "spawn" || folded.Label != "review the diff" || folded.Mode != DescriptorContinuable {
		t.Fatalf("folded = %+v", folded)
	}
	// The first descriptor is authoritative.
	later := session.SessionEvent{Type: EventDescriptor, Seq: 4, Data: toJSONValue(t, DescriptorData{
		Version: SUBAGENT_DESCRIPTOR_VERSION, Mode: DescriptorOneShot, Provider: "other",
	})}
	folded, err = FoldSubagentDescriptor([]session.SessionEvent{event, later})
	if err != nil || folded.Provider != "spawn" {
		t.Fatalf("first descriptor must win: %+v, %v", folded, err)
	}
}

func TestDescriptorRejectsUnknownVersionAndFields(t *testing.T) {
	older := session.SessionEvent{Type: EventDescriptor, Seq: 0, Data: toJSONValue(t, map[string]any{
		"version": 2, "mode": "continuable", "provider": "spawn", "label": "x",
	})}
	folded, err := FoldSubagentDescriptor([]session.SessionEvent{older})
	if err != nil || folded != nil {
		t.Fatalf("an unknown version folds to no descriptor: %+v, %v", folded, err)
	}
	unknownField := session.SessionEvent{Type: EventDescriptor, Seq: 0, Data: toJSONValue(t, map[string]any{
		"version": 3, "mode": "continuable", "provider": "spawn", "label": "x", "extra": true,
	})}
	if _, err := FoldSubagentDescriptor([]session.SessionEvent{unknownField}); err == nil ||
		!strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown field must fail: %v", err)
	}
	missingLabel := session.SessionEvent{Type: EventDescriptor, Seq: 0, Data: toJSONValue(t, map[string]any{
		"version": 3, "mode": "continuable", "provider": "spawn",
	})}
	if _, err := FoldSubagentDescriptor([]session.SessionEvent{missingLabel}); err == nil {
		t.Fatal("a continuable descriptor requires a label")
	}
}

func TestDescriptorToolFilter(t *testing.T) {
	event := session.SessionEvent{Type: EventDescriptor, Seq: 0, Data: toJSONValue(t, map[string]any{
		"version": 3, "mode": "continuable", "provider": "spawn", "label": "x",
		"persona": "terse", "toolFilter": map[string]any{"allow": []any{"read"}},
	})}
	folded, err := FoldSubagentDescriptor([]session.SessionEvent{event})
	if err != nil {
		t.Fatal(err)
	}
	if folded.Persona != "terse" || folded.ToolFilter == nil || len(folded.ToolFilter.Allow) != 1 {
		t.Fatalf("folded = %+v", folded)
	}
	empty := session.SessionEvent{Type: EventDescriptor, Seq: 0, Data: toJSONValue(t, map[string]any{
		"version": 3, "mode": "continuable", "provider": "spawn", "label": "x",
		"toolFilter": map[string]any{},
	})}
	if _, err := FoldSubagentDescriptor([]session.SessionEvent{empty}); err == nil {
		t.Fatal("an empty toolFilter must be refused")
	}
}

func TestCatalogProjection(t *testing.T) {
	s := newTestSession(t)
	projection := SubagentCatalogProjectionDefinition()
	state := projection.Init(s.Header(), 0)
	state = projection.Apply(state, appendEvent(t, s, EventCatalog, CatalogEvent{
		Version: 3, ChildID: "child-1", ChildCreatedAt: 11, Mode: CatalogContinuable, Label: "one", Name: "agent-1",
	}))
	state = projection.Apply(state, appendEvent(t, s, EventCatalog, CatalogEvent{
		Version: 3, ChildID: "child-2", ChildCreatedAt: 12, Mode: CatalogExternal, Name: "agent-2",
	}))
	entries := subagentCatalogEntries(state)
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].ID != "child-1" || entries[0].Label != "one" || entries[0].Name != "agent-1" || entries[0].Mode != CatalogContinuable {
		t.Fatalf("first entry = %+v", entries[0])
	}
	if entries[1].Name != "agent-2" || entries[1].CreatedAt != 12 {
		t.Fatalf("second entry = %+v", entries[1])
	}
	names := CatalogNames(entries)
	if _, ok := names["agent-1"]; !ok {
		t.Fatal("catalog names must include named children")
	}
	// The wire view keeps DSH's member order.
	encoded, err := json.Marshal(entries[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"mode":"continuable","label":"one","id":"child-1","createdAt":11,"name":"agent-1"}` {
		t.Fatalf("catalog wire = %s", encoded)
	}
}

func TestCatalogProjectionIgnoresInheritedFacts(t *testing.T) {
	s := newTestSession(t)
	projection := SubagentCatalogProjectionDefinition()
	// A fork-inherited catalog fact (seq 0) belongs to an ancestor.
	state := projection.Init(s.Header(), 1)
	inherited := session.SessionEvent{Type: EventCatalog, Seq: 0, Data: toJSONValue(t, CatalogEvent{
		Version: 3, ChildID: "ancestor-child", ChildCreatedAt: 1, Mode: CatalogContinuable, Label: "x", Name: "agent-1",
	})}
	state = projection.Apply(state, inherited)
	if entries := subagentCatalogEntries(state); len(entries) != 0 {
		t.Fatalf("inherited facts must be excluded: %+v", entries)
	}
	own := session.SessionEvent{Type: EventCatalog, Seq: 1, Data: toJSONValue(t, CatalogEvent{
		Version: 3, ChildID: "own-child", ChildCreatedAt: 2, Mode: CatalogContinuable, Label: "y", Name: "agent-1",
	})}
	state = projection.Apply(state, own)
	if entries := subagentCatalogEntries(state); len(entries) != 1 || entries[0].ID != "own-child" {
		t.Fatalf("own facts must be kept: %+v", entries)
	}
}

func TestTimingProjection(t *testing.T) {
	s := newTestSession(t)
	projection := SubagentTimingProjectionDefinition()
	state := projection.Init(s.Header(), 0)
	// A pre-descriptor turn start is held until the descriptor arrives.
	state = projection.Apply(state, session.SessionEvent{Type: session.EventTurnStart, Seq: 0, Time: 100,
		Data: toJSONValue(t, session.TurnStartData{Turn: 1})})
	if state.PendingTurnStart == nil || *state.PendingTurnStart != 100 {
		t.Fatalf("pending turn start = %v", state.PendingTurnStart)
	}
	state = projection.Apply(state, session.SessionEvent{Type: EventDescriptor, Seq: 1, Time: 150,
		Data: toJSONValue(t, DescriptorData{Version: 3, Mode: DescriptorContinuable, Provider: "spawn", Label: "x"})})
	if !state.DescriptorSeen || state.Active == nil || state.Active.Since != 100 || state.Active.Through != 150 {
		t.Fatalf("descriptor promotion = %+v", state)
	}
	state = projection.Apply(state, session.SessionEvent{Type: session.EventTurnEnd, Seq: 2, Time: 200,
		Data: toJSONValue(t, session.TurnEndData{Turn: 1, Reason: session.TurnEndReason{Kind: session.TurnEndCompleted}})})
	if state.SettledMs != 100 || state.LastTurnCompleted == nil || !*state.LastTurnCompleted {
		t.Fatalf("settled = %+v", state)
	}
	view := projection.Wire.View(state).(TimingProjection)
	if view.SettledMs != 100 || view.Active != nil {
		t.Fatalf("view = %+v", view)
	}
}

func TestIdentityProjectionResetsOnForkSeed(t *testing.T) {
	projection := SubagentIdentityProjectionDefinition()
	state := projection.Init(session.SessionHeader{}, 0)
	ancestor := session.SessionEvent{Type: EventDescriptor, Seq: 0, Data: toJSONValue(t, DescriptorData{
		Version: 3, Mode: DescriptorOneShot, Provider: "spawn", Label: "ancestor",
	})}
	state = projection.Apply(state, ancestor)
	if state.Identity == nil || state.Identity.Label != "ancestor" {
		t.Fatalf("ancestor identity = %+v", state.Identity)
	}
	own := session.SessionEvent{Type: EventDescriptor, Seq: 5, Data: toJSONValue(t, DescriptorData{
		Version: 3, Mode: DescriptorContinuable, Provider: "spawn", Label: "own",
	})}
	state = projection.Apply(state, own)
	if state.Identity == nil || state.Identity.Label != "own" || state.Identity.Seq != 5 {
		t.Fatalf("own identity = %+v", state.Identity)
	}
	// A malformed current-version payload resets to no value instead of failing.
	broken := session.SessionEvent{Type: EventDescriptor, Seq: 6, Data: toJSONValue(t, map[string]any{
		"version": 3, "mode": "continuable", "provider": "spawn", "label": "x", "extra": 1,
	})}
	state = projection.Apply(state, broken)
	if state.Identity != nil {
		t.Fatalf("a malformed descriptor must reset: %+v", state.Identity)
	}
	if view := projection.Wire.View(state); view != nil {
		t.Fatalf("the no-value view is null, got %v", view)
	}
}

func TestAssistantOutputFold(t *testing.T) {
	turn := 1
	empty := session.SessionEvent{Type: session.EventAssistantMessage, Data: toJSONValue(t, session.AssistantMessageData{
		Turn: turn, Step: 1, Message: llm.Message{Role: llm.RoleAssistant},
		Stream: []llm.AssistantStreamRecord{},
	})}
	fold := &AssistantOutputFold{}
	fold.Push(empty)
	if output := fold.Collect(); output != nil {
		t.Fatalf("an empty message yields no output: %+v", output)
	}
	message := session.SessionEvent{Type: session.EventAssistantMessage, Data: toJSONValue(t, session.AssistantMessageData{
		Turn: turn, Step: 2, Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("done")}},
	})}
	fold.Push(message)
	output := fold.Collect()
	if len(output) != 1 || output[0].Text != "done" {
		t.Fatalf("output = %+v", output)
	}
	// Text-only backends use the streamed fallback.
	streamFold := &AssistantOutputFold{}
	streamFold.PushText("part one ")
	streamFold.PushText("part two")
	streamed := streamFold.Collect()
	if len(streamed) != 1 || streamed[0].Text != "part one part two" {
		t.Fatalf("streamed = %+v", streamed)
	}
	if got := FinalAssistantOutput([]session.SessionEvent{empty, message}); len(got) != 1 {
		t.Fatalf("final output = %+v", got)
	}
}

func TestEpochStopReason(t *testing.T) {
	end := func(kind string) *session.SessionEvent {
		event := session.SessionEvent{Type: session.EventTurnEnd, Data: toJSONValue(t, session.TurnEndData{
			Turn: 1, Reason: session.TurnEndReason{Kind: kind},
		})}
		return &event
	}
	cases := []struct {
		work agent.ConsumedWork
		want StopReason
	}{
		{agent.ConsumedWork{}, StopCompleted},
		{agent.ConsumedWork{DroppedUnrun: true}, StopAborted},
		{agent.ConsumedWork{End: end(session.TurnEndCompleted)}, StopCompleted},
		{agent.ConsumedWork{End: end(session.TurnEndMaxTokens)}, StopMaxTokens},
		{agent.ConsumedWork{End: end(session.TurnEndAborted)}, StopAborted},
		{agent.ConsumedWork{End: end(session.TurnEndInterrupted)}, StopAborted},
		{agent.ConsumedWork{End: end(session.TurnEndError)}, StopError},
		{agent.ConsumedWork{End: end(session.TurnEndBlocked)}, StopRefusal},
		{agent.ConsumedWork{End: end(session.TurnEndForked)}, StopError},
	}
	for _, testCase := range cases {
		if got := EpochStopReason(testCase.work); got != testCase.want {
			t.Fatalf("stop reason for %+v = %q, want %q", testCase.work, got, testCase.want)
		}
	}
}

func TestSettlementMessages(t *testing.T) {
	terminal := Result{Output: []llm.ContentBlock{llm.TextBlock("all done")}, StopReason: StopCompleted}
	message := CreateSettlementMessage("child-1", "agent-1", terminal, true, false)
	if message.Source.Kind != SourceSubagentSettled {
		t.Fatalf("source kind = %q", message.Source.Kind)
	}
	text := contentText(message)
	if !strings.Contains(text, "Background subagent agent-1 finished and will do no further work unless you send it more.") {
		t.Fatalf("summary missing: %s", text)
	}
	if !strings.Contains(text, "Its closing message:\nall done") {
		t.Fatalf("closing text missing: %s", text)
	}
	var source struct {
		Kind           string `json:"kind"`
		Form           string `json:"form"`
		Summary        string `json:"summary"`
		StopReason     string `json:"stopReason"`
		SenderSessionI string `json:"senderSessionId"`
	}
	if err := json.Unmarshal(message.Source.Raw, &source); err != nil {
		t.Fatal(err)
	}
	if source.Kind != SourceSubagentSettled || source.Form != "notice" || source.StopReason != "completed" || source.SenderSessionI != "child-1" {
		t.Fatalf("source = %+v", source)
	}
	omitted := contentText(CreateSettlementMessage("child-1", "agent-1", terminal, true, true))
	if !strings.Contains(omitted, "its closing message is omitted") {
		t.Fatalf("omitted text = %s", omitted)
	}
	silent := contentText(CreateSettlementMessage("child-1", "agent-1", Result{StopReason: StopAborted}, false, false))
	if !strings.Contains(silent, "It left no closing message.") {
		t.Fatalf("silent text = %s", silent)
	}
	if !strings.Contains(silent, "was stopped before it finished") {
		t.Fatalf("aborted summary = %s", silent)
	}
	structured := contentText(CreateSettlementMessage("child-1", "agent-1", Result{
		StopReason: StopCompleted, Structured: map[string]any{"ok": true}, HasStructured: true,
	}, true, false))
	if !strings.Contains(structured, `Structured result: {"ok":true}`) {
		t.Fatalf("structured text = %s", structured)
	}
}

func TestAgentMessageAttribution(t *testing.T) {
	sender := &stubAgent{id: "session-sender"}
	message := CreateAgentMessage(sender, "reviewer", []llm.ContentBlock{llm.TextBlock("hello")})
	text := contentText(message)
	if !strings.HasPrefix(text, "Agent reviewer sent a message: \nhello") {
		t.Fatalf("relay text = %s", text)
	}
	var source struct {
		Kind            string `json:"kind"`
		Form            string `json:"form"`
		SenderSessionID string `json:"senderSessionId"`
	}
	if err := json.Unmarshal(message.Source.Raw, &source); err != nil {
		t.Fatal(err)
	}
	if source.Kind != SourceAgentMessage || source.Form != "relay" || source.SenderSessionID != "session-sender" {
		t.Fatalf("source = %+v", source)
	}
	guided := WithResultDeliveryGuidance([]llm.ContentBlock{llm.TextBlock("task")})
	if len(guided) != 2 || !strings.Contains(guided[1].Text, "delivered automatically") {
		t.Fatalf("guidance = %+v", guided)
	}
}

func TestActivationPoolLimit(t *testing.T) {
	pool := NewActivationPool()
	releaseFirst, err := pool.Reserve(2)
	if err != nil {
		t.Fatal(err)
	}
	releaseSecond, err := pool.Reserve(2)
	if err != nil {
		t.Fatal(err)
	}
	if pool.Size() != 2 {
		t.Fatalf("size = %d", pool.Size())
	}
	if _, err := pool.Reserve(2); err == nil {
		t.Fatal("the pool must refuse beyond capacity")
	} else if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeActivationLimitReached {
		t.Fatalf("limit error = %v", err)
	}
	releaseFirst()
	releaseFirst()
	if pool.Size() != 1 {
		t.Fatalf("release must be idempotent: size = %d", pool.Size())
	}
	releaseSecond()
	if pool.Size() != 0 {
		t.Fatalf("size = %d", pool.Size())
	}
}

func TestChildLockSerializes(t *testing.T) {
	lock := &ChildLock{}
	order := []int{}
	done := make(chan struct{}, 8)
	for i := 0; i < 4; i++ {
		index := i
		go func() {
			_, _ = lock.Run("child", func() (any, error) {
				order = append(order, index)
				return nil, nil
			})
			done <- struct{}{}
		}()
	}
	for i := 0; i < 4; i++ {
		<-done
	}
	if len(order) != 4 {
		t.Fatalf("order = %v", order)
	}
	// One failed critical section must not reject a later caller.
	if _, err := lock.Run("child", func() (any, error) { return nil, errors.New("boom") }); err == nil {
		t.Fatal("the operation's own failure must surface")
	}
	if _, err := lock.Run("child", func() (any, error) { return "ok", nil }); err != nil {
		t.Fatalf("later caller = %v", err)
	}
}

func TestControlFailureMapping(t *testing.T) {
	signal := context.Background()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	mapped := rejectPrompt(NewSubagentError("x", CodeNotResumable, nil), "child", signal)
	if remote := remoteCode(t, mapped); remote != RemoteErrNotResumable {
		t.Fatalf("not-resumable mapped to %q", remote)
	}
	mapped = rejectPrompt(NewSubagentError("x", CodeUnauthorized, nil), "child", signal)
	if remote := remoteCode(t, mapped); remote != RemoteErrUnauthorized {
		t.Fatalf("unauthorized mapped to %q", remote)
	}
	mapped = rejectPrompt(NewSubagentError("x", CodeDraining, nil), "child", signal)
	if remote := remoteCode(t, mapped); remote != RemoteErrDeliveryUnavailable {
		t.Fatalf("draining mapped to %q", remote)
	}
	mapped = rejectPrompt(NewSubagentError("x", CodeModelDoesNotSupportImages, nil), "child", signal)
	if remote := remoteCode(t, mapped); remote != RemoteErrAttachmentInvalid {
		t.Fatalf("images mapped to %q", remote)
	}
	mapped = rejectPrompt(errors.New("boom"), "child", cancelled)
	if remote := remoteCode(t, mapped); remote != "gateway/cancelled" {
		t.Fatalf("cancellation mapped to %q", remote)
	}
	mapped = rejectPrompt(errors.New("boom"), "child", signal)
	if remote := remoteCode(t, mapped); remote != "gateway/internal" {
		t.Fatalf("unknown mapped to %q", remote)
	}
	mapped = rejectModelSelection(NewSubagentError("x", CodePersistenceUnconfirmed, nil), "child", cancelled)
	if remote := remoteCode(t, mapped); remote != RemoteErrModelSelectionUnconfirmed {
		t.Fatalf("unconfirmed mapped to %q", remote)
	}
	mapped = rejectModelSelection(NewSubagentError("x", CodeModelUnavailable, nil), "child", signal)
	if remote := remoteCode(t, mapped); remote != RemoteErrModelUnavailable {
		t.Fatalf("model unavailable mapped to %q", remote)
	}
	if err := validateControlRequest("subagent.prompt", promptViolations(PromptRequest{})); remoteCode(t, err) != "gateway/bad-request" {
		t.Fatalf("invalid prompt = %v", err)
	}
	if err := validateControlRequest("subagent.prompt", promptViolations(PromptRequest{ChildSessionID: "c", Delivery: "queue"})); err != nil {
		t.Fatalf("valid prompt = %v", err)
	}
}

func TestOutOfProcessHelpers(t *testing.T) {
	long := strings.Repeat("é", 3000)
	limited := LimitSubagentDiagnostic(long)
	if len(limited) > MAX_SUBAGENT_DIAGNOSTIC_BYTES {
		t.Fatalf("limited length = %d", len(limited))
	}
	if !strings.HasSuffix(limited, DiagnosticTruncationSuffix) {
		t.Fatal("truncation must be visible")
	}
	if LimitSubagentDiagnostic("short") != "short" {
		t.Fatal("a short diagnostic is unchanged")
	}
	if _, err := AssertUsableCwd("subagent-acp", "cwd", "relative/path"); err == nil {
		t.Fatal("a relative cwd must be refused")
	} else if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeInvalidCwd {
		t.Fatalf("cwd error = %v", err)
	}
	if err := AssertPositiveFinite("subagent-acp", "teardownMs", 0); err == nil {
		t.Fatal("zero must be refused")
	}
	settled := SettleRunResult(RunResultSettlement{
		Attempt:           func() (Result, error) { return Result{}, errors.New("transport") },
		CollectOutput:     func() []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock("partial")} },
		CollectDiagnostic: func() string { return "transport failed" },
		Signal:            context.Background(),
		OnAbort:           func() {},
	})
	if settled.StopReason != StopError || settled.Diagnostic != "transport failed" || len(settled.Output) != 1 {
		t.Fatalf("settled = %+v", settled)
	}
}

func TestDelegationDepth(t *testing.T) {
	depth := 2
	parent := &stubAgent{id: "session-parent", depth: &depth}
	got, err := DelegationDepthOf(parent)
	if err != nil || got != 2 {
		t.Fatalf("depth = %d, %v", got, err)
	}
	childDepth, err := ResolveChildDepth(parent, nil)
	if err != nil || childDepth != 3 {
		t.Fatalf("child depth = %d, %v", childDepth, err)
	}
	cap := 2
	if _, err := ResolveChildDepth(parent, &cap); err == nil {
		t.Fatal("the cap must be enforced")
	} else if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeDepthExceeded {
		t.Fatalf("depth error = %v", err)
	}
	// A runtime option (not the persisted header) is what carries the validated
	// runtime depth, so a negative one is refused here.
	invalid := -1
	broken := &stubAgent{id: "session-broken", options: &agent.AgentOptions{SubagentDepth: &invalid}}
	if _, err := DelegationDepthOf(broken); err == nil {
		t.Fatal("a negative runtime depth must be refused")
	} else if typed, ok := SubagentErrorOf(err); !ok || typed.Code != CodeInvalidDepth {
		t.Fatalf("invalid depth error = %v", err)
	}
}

func TestResolveChildAgentOptions(t *testing.T) {
	maxTokens := 500
	parent := &stubAgent{
		id:      "session-parent",
		options: &agent.AgentOptions{Provider: "test", Model: "m1", ReasoningEffort: "high", MaxTokens: &maxTokens},
		header:  session.SessionHeader{DelegationDepth: intPtr(0)},
	}
	// An inherited route keeps the parent's effort.
	options := ResolveChildAgentOptions(parent, nil, 1)
	if options.Provider != "test" || options.Model != "m1" || options.ReasoningEffort != "high" || options.MaxTokens == nil {
		t.Fatalf("inherited options = %+v", options)
	}
	if options.SubagentDepth == nil || *options.SubagentDepth != 1 {
		t.Fatalf("depth = %v", options.SubagentDepth)
	}
	// A changed route without an effort clears the route-owned effort.
	changed := ResolveChildAgentOptions(parent, &agent.AgentOptions{Model: "m2"}, 1)
	if changed.ReasoningEffort != "" {
		t.Fatalf("route change must clear effort: %+v", changed)
	}
	// An explicit effort survives.
	explicit := ResolveChildAgentOptions(parent, &agent.AgentOptions{Model: "m2", ReasoningEffort: "low"}, 1)
	if explicit.ReasoningEffort != "low" {
		t.Fatalf("explicit effort = %+v", explicit)
	}
}

func TestSnapshotSubagentCatalogWireVersion(t *testing.T) {
	if SUBAGENT_CATALOG_VERSION != 3 {
		t.Fatalf("catalog version = %d", SUBAGENT_CATALOG_VERSION)
	}
	if SUBAGENT_DESCRIPTOR_VERSION != 3 {
		t.Fatalf("descriptor version = %d", SUBAGENT_DESCRIPTOR_VERSION)
	}
	if !IsAgentName("agent-1") || IsAgentName("agent-1/agent-2") {
		t.Fatal("paths are not single names")
	}
}

// --- helpers -------------------------------------------------------------

// stubAgent is a structural Agent for the pure-spec tests.
type stubAgent struct {
	id      session.SessionID
	options *agent.AgentOptions
	header  session.SessionHeader
	depth   *int
	session *session.Session
	// selection, when set, is the model handle's durable current choice and
	// wins over the configured options.
	selection *agent.ModelSelection
	// ctx is the agent-scoped context, created on first use.
	ctx *cordis.Context
}

func (s *stubAgent) ID() session.SessionID        { return s.id }
func (s *stubAgent) Options() *agent.AgentOptions { return s.options }
func (s *stubAgent) Session() *session.Session {
	if s.session == nil {
		header := s.header
		header.ID = s.id
		header.Version = session.SessionFormatVersion
		if s.depth != nil {
			header.DelegationDepth = s.depth
		}
		built, err := session.NewSession(s.id, nil, &header, nil, nil)
		if err != nil {
			panic(err)
		}
		s.session = built
	}
	return s.session
}
func (s *stubAgent) Model() agent.Model {
	return stubModel{options: s.options, selection: s.selection}
}
func (s *stubAgent) Inbox() agent.Inbox        { panic("stubAgent.Inbox") }
func (s *stubAgent) Status() agent.AgentStatus { return agent.StatusIdle }
func (s *stubAgent) Ctx() cordis.Context {
	if s.ctx == nil {
		root := cordis.Root()
		s.ctx = &root
	}
	return *s.ctx
}
func (s *stubAgent) Cancel(session.AgentCancelCause, *agent.CancelOptions) error { return nil }
func (s *stubAgent) WhenIdle(context.Context) error                              { return nil }
func (s *stubAgent) RunMaintenance(func(context.Context) (any, error)) (any, error) {
	panic("stubAgent.RunMaintenance")
}
func (s *stubAgent) Send(llm.Message, agent.InboxTarget, bool) error { return nil }
func (s *stubAgent) Followup(llm.Message) error                      { return nil }
func (s *stubAgent) Steer(llm.Message) error                         { return nil }
func (s *stubAgent) Inject(llm.Message) error                        { return nil }

// stubModel is a model handle that records nothing.
type stubModel struct {
	options   *agent.AgentOptions
	selection *agent.ModelSelection
}

func (m stubModel) Current() *agent.ModelSelection {
	if m.selection != nil {
		copied := *m.selection
		return &copied
	}
	if m.options == nil || m.options.Provider == "" || m.options.Model == "" {
		return nil
	}
	return &agent.ModelSelection{Provider: m.options.Provider, Model: m.options.Model, ReasoningEffort: m.options.ReasoningEffort}
}
func (stubModel) Select(agent.ModelSelection) error { return nil }

func intPtr(value int) *int { return &value }

// toJSONValue converts a Go value into the session event payload shape.
func toJSONValue(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := sf.ParseJSON(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

// contentText joins the text blocks of one message.
func contentText(message llm.Message) string {
	parts := make([]string, 0, len(message.Content))
	for _, block := range message.Content {
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// remoteCode reads the Remote error code of one mapped failure.
func remoteCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	if coded, ok := err.(interface{ ErrorCode() string }); ok {
		return coded.ErrorCode()
	}
	if value, ok := err.(*gateway.RemoteError); ok {
		return value.Code
	}
	t.Fatalf("error %T carries no code", err)
	return ""
}

// toolsRestriction keeps the tools import meaningful in this file.
var _ = tools.ToolRestriction{}
