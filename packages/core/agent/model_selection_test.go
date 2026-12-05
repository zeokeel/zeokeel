// Port of DSH packages/core/agent/tests/model-selection.spec.ts.

package agent_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

var initial = agent.ModelSelection{Provider: "alpha", Model: "a0"}

type selectionWorld struct {
	ctx         cordis.Context
	agent       *agenttest.Stub
	session     *session.Session
	projections *sessionprojection.SessionProjectionRegistry
	handle      *sessionprojection.ProjectionHandle[*agent.ModelSelectionProjectionState]
	sessions    *session.SessionStore
}

func selectionHarness(t *testing.T, options agent.AgentOptions) *selectionWorld {
	t.Helper()
	ctx := root(t)
	must(ctx.Plugin(session.Plugin{}, nil))
	must(ctx.Plugin(sessionprojection.Plugin{}, nil))
	w := &selectionWorld{ctx: ctx}
	w.projections, _ = cordis.Get(ctx, sessionprojection.Key)
	w.sessions, _ = cordis.Get(ctx, session.Key)
	w.handle = must(sessionprojection.Register(ctx, agent.ModelSelectionProjectionDefinition()))
	w.session = must(w.sessions.Create(ctx, "model-selection", nil))
	w.agent = agenttest.WithSession(ctx, w.session)
	*w.agent.Options() = options
	w.agent.SetModel(agent.NewAgentModel(w.handle.ReaderFor(w.session), w.session, w.agent.Options()))
	return w
}

func (w *selectionWorld) current() *agent.ModelSelection { return w.agent.Model().Current() }

func (w *selectionWorld) record(t *testing.T, selection agent.ModelSelection) {
	t.Helper()
	if err := w.agent.Model().Select(selection); err != nil {
		t.Fatal(err)
	}
}

func header(t *testing.T, s *session.Session, config agent.ModelSelection, adapterDefaults *llm.LlmCallConfigAdapterDefaults) {
	t.Helper()
	data := session.RequestHeaderData{
		Header: session.EpochHeader{Config: llm.LlmCallConfig{Provider: config.Provider, Model: config.Model, LlmCallControls: llm.LlmCallControls{ReasoningEffort: config.ReasoningEffort}}, AdapterDefaults: adapterDefaults},
		Reason: session.HeaderInitial,
	}
	must(s.Append(session.EventRequestHeader, data, nil))
}

func (w *selectionWorld) view(t *testing.T, s *session.Session) string {
	t.Helper()
	snapshot := must(w.projections.Snapshot(s, nil))
	return string(must(json.Marshal(snapshot.Values[agent.ModelSelectionProjectionKey])))
}

func eq(t *testing.T, got *agent.ModelSelection, want *agent.ModelSelection) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func sel(provider, model, effort string) *agent.ModelSelection {
	return &agent.ModelSelection{Provider: provider, Model: model, ReasoningEffort: llm.ReasoningEffortID(effort)}
}

func TestUsesInitialOptionsOnlyUntilASelectionOrRequestIsRecorded(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{})
	eq(t, w.current(), nil)
	w.agent.Options().Provider = "alpha"
	eq(t, w.current(), nil)
	w.agent.Options().Model = "a0"
	eq(t, w.current(), &initial)
	if got := w.view(t, w.session); got != `{"lastUsed":null,"next":null}` {
		t.Fatal(got)
	}
	w.record(t, initial)
	if events := w.session.Events(); len(events) != 1 || events[0].Type != agent.EventModelSelection {
		t.Fatalf("%v", events)
	}
	selected := *sel("beta", "b1", "high")
	w.record(t, selected)
	read := w.current()
	read.Model = "also mutated"
	eq(t, w.current(), sel("beta", "b1", "high"))
	w.record(t, *w.current())
	if len(w.session.Events()) != 2 {
		t.Fatal("equal selection recorded")
	}
	w.agent.Options().Model = "other initial model"
	if w.current().Model != "b1" {
		t.Fatal("options override a recorded selection")
	}
	if got := string(must(json.Marshal(w.session.Events()[1].Data))); got != `{"provider":"beta","model":"b1","reasoningEffort":"high"}` {
		t.Fatal(got)
	}
}

func TestRetiresOnlyAMatchingPendingSelectionAndReconstructsItFromTheLog(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
	header(t, w.session, initial, nil)
	selected := sel("beta", "b1", "high")
	w.record(t, *selected)
	for _, config := range []*agent.ModelSelection{sel("other", "b1", "high"), sel("beta", "other", "high"), sel("beta", "b1", "low")} {
		header(t, w.session, *config, nil)
		eq(t, w.handle.StateOf(w.session).Pending, selected)
	}
	restored := must(session.NewSession("restored", w.session.Events(), nil, nil, nil))
	restoredModel := agent.NewAgentModel(w.handle.ReaderFor(restored), restored, nil)
	eq(t, restoredModel.Current(), selected)
	header(t, w.session, *selected, nil)
	state := w.handle.StateOf(w.session)
	eq(t, state.LastUsed, selected)
	eq(t, state.Pending, nil)
	eq(t, w.current(), selected)
	header(t, w.session, *selected, nil)
	if w.handle.StateOf(w.session) != state {
		t.Fatal("identical header replaced the state")
	}
}

func TestLeavesAdapterDefaultedReasoningUnselectedWhileRetainingExplicitEffort(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
	selected := sel("beta", "b1", "")
	w.record(t, *selected)
	header(t, w.session, *sel("beta", "b1", "high"), &llm.LlmCallConfigAdapterDefaults{ReasoningEffort: true})
	state := w.handle.StateOf(w.session)
	eq(t, state.LastUsed, selected)
	eq(t, state.Pending, nil)
	eq(t, w.current(), selected)
	if got := w.view(t, w.session); got != `{"lastUsed":{"provider":"beta","model":"b1"},"next":{"provider":"beta","model":"b1"}}` {
		t.Fatal(got)
	}
	header(t, w.session, *sel("beta", "b1", "low"), nil)
	eq(t, w.current(), sel("beta", "b1", "low"))
}

func TestReusesFoldStateForDuplicateRecordedSelectionsAndUnrelatedEvents(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
	w.record(t, *sel("beta", "b1", ""))
	state := w.handle.StateOf(w.session)
	must(w.session.Append(agent.EventModelSelection, *sel("beta", "b1", ""), nil))
	must(w.session.Append(session.EventTurnStart, session.TurnStartData{Turn: 1}, nil))
	if w.handle.StateOf(w.session) != state {
		t.Fatal("state replaced")
	}
}

func TestReplacesTheCompleteSelectionAndClearsAnOmittedExplicitEffort(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
	w.record(t, *sel("alpha", "a0", "high"))
	w.record(t, initial)
	eq(t, w.current(), &initial)
	if len(w.session.Events()) != 2 {
		t.Fatal(len(w.session.Events()))
	}
	w.record(t, initial)
	if len(w.session.Events()) != 2 {
		t.Fatal(len(w.session.Events()))
	}
}

func TestInheritsModelRecordsBeforeAForkRecordsItsChoice(t *testing.T) {
	for _, origin := range []session.SessionOrigin{session.OriginSubagent, ""} {
		w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
		header(t, w.session, initial, nil)
		inherited := sel("parent", "pending", "high")
		w.record(t, *inherited)
		seed := w.session.Events()
		count := session.SessionLogOffset(len(seed))
		child := must(w.sessions.Create(w.ctx, session.SessionID("model-child"), &session.CreateSessionOptions{
			Seed: seed, InheritedEventCount: &count, Meta: &session.SessionHeaderMeta{IsSeeded: true, Origin: origin},
		}))
		model := agent.NewAgentModel(w.handle.ReaderFor(child), child, &agent.AgentOptions{Provider: "child", Model: "initial"})
		eq(t, model.Current(), inherited)
		if got := w.view(t, child); got != `{"lastUsed":{"provider":"alpha","model":"a0"},"next":{"provider":"parent","model":"pending","reasoningEffort":"high"}}` {
			t.Fatal(got)
		}
		own := sel("child", "selected", "")
		if err := model.Select(*own); err != nil {
			t.Fatal(err)
		}
		header(t, child, *sel("child", "earlier", ""), nil)
		eq(t, model.Current(), own)
		if got := w.view(t, child); got != `{"lastUsed":{"provider":"child","model":"earlier"},"next":{"provider":"child","model":"selected"}}` {
			t.Fatal(got)
		}
	}
}

func TestRebuildsSelectionFromAMissingCheckpointAndReplaysASuffix(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
	header(t, w.session, initial, nil)
	w.record(t, *sel("parent", "pending", ""))
	rows := must(w.projections.Checkpoint(w.session))
	suffixStart := w.session.Seq()
	header(t, w.session, *sel("parent", "pending", "high"), &llm.LlmCallConfigAdapterDefaults{ReasoningEffort: true})
	events := w.session.Events()
	complete := must(w.projections.Restore(sessionprojection.ProjectionCheckpoint{}, events, 0, w.session.Header(), w.session.InheritedEventCount()))
	suffix := must(w.projections.Restore(rows, events[suffixStart:], suffixStart, w.session.Header(), w.session.InheritedEventCount()))
	want := `{"lastUsed":{"provider":"parent","model":"pending"},"next":{"provider":"parent","model":"pending"}}`
	for _, result := range []sessionprojection.RestoreResult{complete, suffix} {
		if got := string(must(json.Marshal(result.Snapshot.Values[agent.ModelSelectionProjectionKey]))); got != want {
			t.Fatal(got)
		}
	}
	// A row from an older stateVersion refolds from the log.
	old := sessionprojection.ProjectionCheckpoint{agent.ModelSelectionProjectionKey: {Ver: 2, Seq: 0, Val: json.RawMessage(`{"lastUsed":null,"pending":null}`)}}
	refolded := must(w.projections.Restore(old, events, 0, w.session.Header(), w.session.InheritedEventCount()))
	if got := string(must(json.Marshal(refolded.Snapshot.Values[agent.ModelSelectionProjectionKey]))); got != want {
		t.Fatal(got)
	}
}

// --- installModelSelection ---

var input = llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("continue")}, llm.MessageSource{Kind: llm.SourceUser})

func noticeText(from, to string) (string, string) {
	return "[model changed: assistant turns above this point were generated by " + from + "; the session continues with " + to + "]",
		`{"kind":"model-selection","form":"notice","summary":"` + from + ` → ` + to + `"}`
}

type preStepOptions struct {
	messages []llm.Message
	offered  []llm.Message
	step     int
	signal   context.Context
	reject   bool
}

func preStep(t *testing.T, a agent.Agent, selection agent.ModelSelection, options preStepOptions) agent.PreStepDecision {
	t.Helper()
	if options.messages == nil {
		options.messages = []llm.Message{input}
	}
	if options.offered == nil {
		options.offered = []llm.Message{input}
	}
	if options.step == 0 {
		options.step = 1
	}
	if options.signal == nil {
		options.signal = context.Background()
	}
	decision, err := agent.Waterfall(agent.AgentEvents(a.Ctx(), a, nil), options.signal, agent.EventPreStep,
		agent.PreStepPayload{Turn: 1, Step: options.step, Messages: options.offered, ModelSelection: selection},
		func(context.Context) (agent.PreStepDecision, error) {
			if options.reject {
				return agent.PreStepDecision{Kind: agent.DecisionReject}, nil
			}
			return agent.PreStepDecision{Kind: agent.DecisionEnter, Messages: options.messages, StartsRequestSeries: true}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	return decision
}

// shape renders admitted messages as "input" or the notice text/source.
func shape(messages []llm.Message) []string {
	out := []string{}
	for _, message := range messages {
		if message.ID == input.ID {
			out = append(out, "input")
			continue
		}
		text := ""
		if len(message.Content) > 0 {
			text = message.Content[0].Text
		}
		out = append(out, text+" "+string(must(json.Marshal(message.Source))))
	}
	return out
}

func notice(from, to string) string {
	text, source := noticeText(from, to)
	return text + " " + source
}

func TestAnnouncesTheFixedStepRouteAndRepeatsBeforeAHeaderCommits(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
	header(t, w.session, initial, nil)
	must(agent.InstallModelSelection(w.ctx))
	w.record(t, *sel("alpha", "future", ""))
	selected := *sel("beta", "b1", "")
	for range 2 {
		decision := preStep(t, w.agent, selected, preStepOptions{})
		if !decision.StartsRequestSeries || !reflect.DeepEqual(shape(decision.Messages), []string{"input", notice("alpha/a0", "beta/b1")}) {
			t.Fatalf("%v", shape(decision.Messages))
		}
	}
	header(t, w.session, selected, nil)
	if got := shape(preStep(t, w.agent, selected, preStepOptions{}).Messages); !reflect.DeepEqual(got, []string{"input"}) {
		t.Fatalf("%v", got)
	}
	if got := shape(preStep(t, w.agent, *sel("beta", "b2", ""), preStepOptions{}).Messages); !reflect.DeepEqual(got, []string{"input", notice("b1", "b2")}) {
		t.Fatalf("%v", got)
	}
}

func TestPlacesTheNoticeAfterTheInputAndBeforeAContextSnapshot(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
	header(t, w.session, initial, nil)
	must(agent.InstallModelSelection(w.ctx))
	snapshot := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("<system-reminder>now</system-reminder>")}, llm.MessageSource{
		Kind: "time-context", Raw: json.RawMessage(`{"kind":"time-context","form":"snapshot","sections":[{"name":"time-context","text":"now"}]}`),
	})
	decision := preStep(t, w.agent, *sel("beta", "b1", ""), preStepOptions{messages: []llm.Message{input, snapshot}})
	got := shape(decision.Messages)
	if len(got) != 3 || got[0] != "input" || got[1] != notice("alpha/a0", "beta/b1") || decision.Messages[2].ID != snapshot.ID {
		t.Fatalf("%v", got)
	}
}

func TestDoesNotAnnounceInitialSameRouteEffortOnlyRejectedAbortedOrDisposedSteps(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
	disposer := must(agent.InstallModelSelection(w.ctx))
	only := []string{"input"}
	check := func(decision agent.PreStepDecision) {
		t.Helper()
		if got := shape(decision.Messages); !reflect.DeepEqual(got, only) {
			t.Fatalf("%v", got)
		}
	}
	check(preStep(t, w.agent, initial, preStepOptions{}))
	header(t, w.session, initial, nil)
	check(preStep(t, w.agent, initial, preStepOptions{}))
	check(preStep(t, w.agent, *sel("alpha", "a0", "high"), preStepOptions{}))
	selected := *sel("alpha", "a1", "")
	if decision := preStep(t, w.agent, selected, preStepOptions{reject: true}); decision.Kind != agent.DecisionReject {
		t.Fatalf("%+v", decision)
	}
	aborted, cancel := context.WithCancel(context.Background())
	cancel()
	check(preStep(t, w.agent, selected, preStepOptions{signal: aborted}))
	disposer.Dispose()
	check(preStep(t, w.agent, selected, preStepOptions{}))
}

func TestPreservesEmptyNoCallDecisionsAndAnnouncesAnEmptyToolContinuation(t *testing.T) {
	w := selectionHarness(t, agent.AgentOptions{Provider: "alpha", Model: "a0"})
	header(t, w.session, initial, nil)
	must(agent.InstallModelSelection(w.ctx))
	selected := *sel("alpha", "a1", "")
	if got := preStep(t, w.agent, selected, preStepOptions{messages: []llm.Message{}}).Messages; len(got) != 0 {
		t.Fatalf("%v", shape(got))
	}
	if got := preStep(t, w.agent, selected, preStepOptions{messages: []llm.Message{}, step: 2}).Messages; len(got) != 0 {
		t.Fatalf("%v", shape(got))
	}
	got := shape(preStep(t, w.agent, selected, preStepOptions{messages: []llm.Message{}, offered: []llm.Message{}, step: 2}).Messages)
	if !reflect.DeepEqual(got, []string{notice("a0", "a1")}) {
		t.Fatalf("%v", got)
	}
}
