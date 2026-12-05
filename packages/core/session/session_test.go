// Port of selected cases from DSH packages/core/session/tests/session.spec.ts,
// store-membership.spec.ts, append.spec.ts, scoped.spec.ts, fork.spec.ts and
// plugin-records.spec.ts.

package session

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func appendUser(t testing.TB, s *Session, id string) SessionEvent {
	t.Helper()
	event, err := s.Append(EventUserMessage, llm.Message{Role: "user", ID: llm.MessageID(id), Content: []llm.ContentBlock{llm.TextBlock("hello " + id)}, Source: llm.MessageSource{Kind: "user"}}, &SurfaceIntent{SurfaceOp: AppendOp})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func TestStoreCreateAppendPublish(t *testing.T) {
	root, store := newStore(t)
	var seen []string
	_, err := OnEvent(root, func(s *Session, e SessionEvent) { seen = append(seen, e.Type) })
	mustOK(t, err)
	var created, disposed []SessionID
	_, _ = OnCreated(root, func(s *Session) error { created = append(created, s.ID()); return nil })
	_, _ = OnDisposed(root, func(s *Session) { disposed = append(disposed, s.ID()) })
	fiber, err := root.Plugin(funcPlugin(func(ctx cordis.Context) error {
		s, err := store.Create(ctx, "", nil)
		if err != nil {
			return err
		}
		if s.ID() != "session-1" {
			t.Errorf("minted id %s", s.ID())
		}
		_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
		return err
	}), nil)
	mustOK(t, err)
	if len(created) != 1 || strings.Join(seen, ",") != "turn/start" {
		t.Fatal(created, seen)
	}
	s, ok := store.Get("session-1")
	if !ok || len(store.List()) != 1 {
		t.Fatal("not live")
	}
	appendUser(t, s, "u1")
	messages, err := s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 1 || messages[0].ID != "u1" {
		t.Fatal(messages)
	}
	mustOK(t, fiber.Dispose())
	if len(disposed) != 1 {
		t.Fatal(disposed)
	}
	if _, ok := store.Get("session-1"); ok {
		t.Fatal("still live")
	}
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 2}, nil)
	mustErr(t, err, `session "session-1" cannot append outside a SessionStore`)
}

func TestStoreRejectsDuplicateAndRelativeCwd(t *testing.T) {
	root, store := newStore(t)
	_, err := store.Create(root, "dup", nil)
	mustOK(t, err)
	_, err = store.Create(root, "dup", nil)
	mustErr(t, err, `session "dup" already exists`)
	_, err = store.Create(root, "rel", &CreateSessionOptions{Meta: &SessionHeaderMeta{Cwd: "relative"}})
	mustErr(t, err, "session header cwd must be an absolute path")
}

func TestCreatedVetoRollsBackWithPairedDisposal(t *testing.T) {
	root, store := newStore(t)
	var disposed int
	_, _ = OnCreated(root, func(*Session) error { return errors.New("veto") })
	_, _ = OnDisposed(root, func(*Session) { disposed++ })
	_, err := store.Create(root, "vetoed", nil)
	mustErr(t, err, "veto")
	if _, ok := store.Get("vetoed"); ok || disposed != 1 {
		t.Fatal("veto must roll back with a paired disposal", disposed)
	}
}

func TestPreparedSessionIsReadOnlyUntilAnnounced(t *testing.T) {
	_, store := newStore(t)
	s, err := store.Prepare("prep", nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustErr(t, err, `session "prep" cannot append outside a SessionStore`)
	detach, err := store.Enter(s)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustErr(t, err, `session "prep" cannot append before session/created completes`)
	mustOK(t, store.Announce(s))
	mustErr(t, store.Announce(s), `session "prep" was already announced`)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	detach()
	detach()
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 2}, nil)
	mustErr(t, err, "cannot append outside a SessionStore")
}

func TestIndependentSessionAppendsWithoutPublication(t *testing.T) {
	s, err := NewSession("detached", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, s, "u")
	if s.Seq() != 1 {
		t.Fatal(s.Seq())
	}
}

func TestAppendRejectsNonJSONAndSurfaceMisuse(t *testing.T) {
	s, err := NewSession("x", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append("fixture/data", map[string]any{"bad": math.NaN()}, nil)
	mustErr(t, err, `session event "fixture/data" carries non-JSON-serializable data`)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, &SurfaceIntent{SurfaceOp: AppendOp})
	mustErr(t, err, `session event "turn/start" is not surface-eligible and cannot carry surfaceOp`)
	_, err = s.Append(EventUserMessage, jv(t, userMsg), nil)
	mustErr(t, err, `session event "user/message" is surface-eligible and requires a surfaceOp marker`)
	_, err = s.Append(EventAssistantMessage, jv(t, `{"turn":1,"step":1,"stream":[],"message":`+assistantMsg+`}`), &SurfaceIntent{SurfaceOp: AppendOp, SourceEventSeqs: []SessionSeq{}})
	mustErr(t, err, "assistant/message embeds its source stream and cannot carry sourceEventSeqs")
	if s.Seq() != 0 {
		t.Fatal("rejected appends must not change the log")
	}
}

func TestAppendEventShapeIsDSHOrdered(t *testing.T) {
	s, err := NewSession("x", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, s, "u0")
	event, err := s.Append(EventToolResult, ToolResultData{Turn: 1, Step: 1, Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: "c", Content: []llm.ContentBlock{llm.TextBlock("ok")}})}, &SurfaceIntent{SurfaceOp: AppendOp, SourceEventSeqs: []SessionSeq{0}})
	mustOK(t, err)
	raw, _ := event.MarshalJSON()
	if !strings.HasPrefix(string(raw), `{"type":"tool/result","seq":1,"time":`) || !strings.HasSuffix(string(raw), `,"sourceEventSeqs":[0],"surfaceOp":"append"}`) {
		t.Fatal(string(raw))
	}
}

func TestAppendBatchPublishesCompleteGroup(t *testing.T) {
	root, store := newStore(t)
	s, err := store.Create(root, "batch", nil)
	mustOK(t, err)
	var observed []string
	_, _ = OnEvent(root, func(s *Session, e SessionEvent) {
		current, ok := s.CurrentBatchPublication()
		if !ok || current.Seq != e.Seq || s.Seq() != 2 || len(s.Surface().Nodes()) != 1 {
			t.Errorf("observer must see the complete batch")
		}
		observed = append(observed, e.Type)
	})
	events, err := s.AppendBatch([]SessionEventInput{
		{Type: EventTurnStart, Data: TurnStartData{Turn: 1}},
		{Type: EventUserMessage, Data: jv(t, userMsg), Surface: &SurfaceIntent{SurfaceOp: AppendOp}},
	})
	mustOK(t, err)
	if len(events) != 2 || strings.Join(observed, ",") != "turn/start,user/message" {
		t.Fatal(observed)
	}
	empty, err := s.AppendBatch(nil)
	mustOK(t, err)
	if len(empty) != 0 || s.Seq() != 2 {
		t.Fatal("empty batch")
	}
	_, err = s.AppendBatch([]SessionEventInput{
		{Type: EventTurnStart, Data: TurnStartData{Turn: 2}},
		{Type: EventUserMessage, Data: jv(t, userMsg)},
	})
	mustErr(t, err, "requires a surfaceOp marker")
	if s.Seq() != 2 {
		t.Fatal("an invalid member rejects the whole group")
	}
}

func TestReentrantAppendIsContained(t *testing.T) {
	root, store := newStore(t)
	s, err := store.Create(root, "reentrant", nil)
	mustOK(t, err)
	var reentry error
	_, _ = OnEvent(root, func(s *Session, e SessionEvent) {
		if e.Type == EventTurnStart {
			_, reentry = s.Append(EventTurnEnd, TurnEndData{Turn: 1, Reason: TurnEndReason{Kind: TurnEndCompleted}}, nil)
		}
	})
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	mustErr(t, reentry, "session append cannot reenter while another append is being published")
	if s.Seq() != 1 {
		t.Fatal(s.Seq())
	}
}

func TestConcurrentAppendsStayContiguous(t *testing.T) {
	root, store := newStore(t)
	s, err := store.Create(root, "concurrent", nil)
	mustOK(t, err)
	var mu sync.Mutex
	var seqs []SessionSeq
	_, _ = OnEvent(root, func(_ *Session, e SessionEvent) {
		mu.Lock()
		seqs = append(seqs, e.Seq)
		mu.Unlock()
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			for j := 0; j < 25; j++ {
				if _, err := s.Append("fixture/tick", map[string]int{"n": j}, nil); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	for i, seq := range seqs {
		if int(seq) != i {
			t.Fatalf("publication order %v", seqs[:i+1])
		}
	}
	if s.Seq() != 200 {
		t.Fatal(s.Seq())
	}
}

func TestScopedDispatchCarriers(t *testing.T) {
	root, store := newStore(t)
	agentKey := &struct{ name string }{"agent"}
	agentScope, err := scope.CreateScope(root, agentKey, nil)
	mustOK(t, err)
	otherScope, err := scope.CreateScope(root, &struct{ name string }{"other"}, nil)
	mustOK(t, err)
	var agentSeen, otherSeen, globalSeen int
	_, _ = OnEvent(agentScope.Ctx, func(*Session, SessionEvent) { agentSeen++ })
	_, _ = OnEvent(otherScope.Ctx, func(*Session, SessionEvent) { otherSeen++ })
	_, _ = OnEvent(root, func(*Session, SessionEvent) { globalSeen++ })
	scopedStore := NewSessionStore(agentScope.Ctx)
	s, err := scopedStore.Create(agentScope.Ctx, "scoped", nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	bare, err := store.Create(root, "bare", nil)
	mustOK(t, err)
	_, err = bare.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	if agentSeen != 1 || otherSeen != 0 || globalSeen != 2 {
		t.Fatal(agentSeen, otherSeen, globalSeen)
	}
}

func TestFlush(t *testing.T) {
	root, store := newStore(t)
	s, err := store.Create(root, "flush", nil)
	mustOK(t, err)
	participated, err := store.Flush(context.Background(), s)
	if err != nil || participated {
		t.Fatal(participated, err)
	}
	var mu sync.Mutex
	var order []string
	release := make(chan struct{})
	_, _ = OnFlush(root, func(context.Context, *Session) error {
		<-release
		mu.Lock()
		order = append(order, "slow")
		mu.Unlock()
		return errors.New("first")
	})
	_, _ = OnFlush(root, func(context.Context, *Session) error {
		mu.Lock()
		order = append(order, "fast")
		mu.Unlock()
		close(release)
		return errors.New("second")
	})
	participated, err = store.Flush(context.Background(), s)
	if !participated || err == nil || err.Error() != "first" || strings.Join(order, ",") != "fast,slow" {
		t.Fatal(participated, err, order)
	}
	detached, _ := NewSession("never-entered", nil, nil, nil, nil)
	_, err = store.Flush(context.Background(), detached)
	mustErr(t, err, `session "never-entered" is not live in this store`)
}

func TestForkStore(t *testing.T) {
	root, store := newStore(t)
	source, err := store.Create(root, "source", &CreateSessionOptions{Meta: &SessionHeaderMeta{Cwd: "/work"}})
	mustOK(t, err)
	child, err := store.Fork(root, source, nil, "")
	mustOK(t, err)
	if !child.Header().IsSeeded || child.InheritedEventCount() != 0 || child.Header().Cwd != "/work" {
		t.Fatal(child.Header())
	}
	eqStrings(t, types(child.Events()), []string{"session/end-seed"})

	_, err = source.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	appendUser(t, source, "u1")
	_, err = source.Append(EventStepStart, StepData{Turn: 1, Step: 1}, nil)
	mustOK(t, err)
	_, err = source.Append(EventAssistantMessage, jv(t, `{"turn":1,"step":1,"stream":[],"message":{"role":"assistant","id":"a","content":[{"type":"tool-call","id":"c1","name":"bash","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}}}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	_, err = source.Append(EventToolCall, ToolCallData{Turn: 1, Step: 1, CallID: "c1", Name: "bash", Arguments: "{}"}, nil)
	mustOK(t, err)
	child, err = store.Fork(root, SessionID("source"), nil, "child")
	mustOK(t, err)
	eqStrings(t, types(child.Events()), []string{"turn/start", "user/message", "step/start", "assistant/message", "tool/call", "session/end-seed", "tool/result", "step/end", "turn/end"})
	if child.InheritedEventCount() != 5 || child.FirstLifecycleSeq() != 5 {
		t.Fatal(child.InheritedEventCount(), child.FirstLifecycleSeq())
	}
	result := child.Events()[6]
	if get(get(result.Data, "error"), "code") != ToolOutcomeUnknown || sf.Stringify(seqValues(result.SourceEventSeqs)) != "[4]" {
		t.Fatal(sf.Stringify(result.ToObject()))
	}
	_, err = store.Fork(root, source, seqPtr(99), "")
	if fe, ok := AsSessionForkError(err); !ok || fe.Code != ForkInvalidBoundary || !strings.Contains(err.Error(), `fork boundary 99 does not exist in session "source" (last seq: 4)`) {
		t.Fatal(err)
	}
	_, err = store.Fork(root, SessionID("missing"), nil, "")
	if fe, ok := AsSessionForkError(err); !ok || fe.Code != ForkSessionNotFound {
		t.Fatal(err)
	}
	detached, _ := NewSession("source", nil, nil, nil, nil)
	_, err = store.Fork(root, detached, nil, "")
	if fe, ok := AsSessionForkError(err); !ok || fe.Code != ForkSessionNotLive {
		t.Fatal(err)
	}
	_, err = store.Fork(root, source, seqPtr(99), "child")
	if fe, ok := AsSessionForkError(err); !ok || fe.Code != ForkSessionAlreadyExists {
		t.Fatal(err)
	}
}

func TestPluginRecords(t *testing.T) {
	root, store := newStore(t)
	s, err := store.Create(root, "records", nil)
	mustOK(t, err)
	seq, err := AppendPluginRecord(s, "plugin:example/state", map[string]any{"value": 1})
	mustOK(t, err)
	event, _ := s.EventAt(seq)
	record, ok := PluginRecordOf(event)
	if !ok || record.Type != "plugin:example/state" || !event.Ignorable || len(s.Surface().Nodes()) != 0 {
		t.Fatal(record, event)
	}
	raw, _ := event.MarshalJSON()
	if !strings.HasSuffix(string(raw), `"data":{"value":1},"ignorable":true}`) {
		t.Fatal(string(raw))
	}
	_, err = AppendPluginRecord(s, "plugin:Bad", 1)
	mustErr(t, err, `plugin record type "plugin:Bad" must be "plugin:" followed by lowercase slash-separated segments`)
	_, err = AppendPluginRecord(s, "plugin:ok", math.Inf(1))
	mustErr(t, err, `plugin record "plugin:ok" carries non-JSON-serializable data`)
	known := ev(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1},"ignorable":true}`)
	if _, ok := PluginRecordOf(known); ok {
		t.Fatal("known event read as record")
	}
	// Records carry through a restore.
	restored, err := RestoreSession("records", s.Events(), s.Header(), 0, SeedDetached, nil)
	mustOK(t, err)
	if _, ok := PluginRecordOf(restored.Events()[0]); !ok {
		t.Fatal("record lost on restore")
	}
}

func TestRequestHeaderAndContextFolds(t *testing.T) {
	s, err := NewSession("hdr", nil, nil, nil, nil)
	mustOK(t, err)
	if s.RequestHeader() != nil || s.RequestContext() != nil {
		t.Fatal("empty folds")
	}
	_, err = s.Append(EventRequestHeader, jv(t, `{"header":{"config":{"provider":"p","model":"m"},"tools":[]},"reason":"initial"}`), nil)
	mustErr(t, err, "must omit empty tools")
	_, err = s.Append(EventRequestHeader, jv(t, `{"header":{"config":{"provider":"p","model":"m"},"system":"x"},"reason":"initial"}`), nil)
	mustErr(t, err, "must omit header.system; use system/message")
	_, err = s.Append(EventRequestHeader, RequestHeaderData{Header: EpochHeader{Config: llm.LlmCallConfig{Provider: "p", Model: "m"}, Tools: []llm.ToolSchema{{Name: "bash", Description: "run", Parameters: []byte(`{"type":"object"}`)}}}, Reason: HeaderInitial}, nil)
	mustOK(t, err)
	header := s.RequestHeader()
	if header == nil || header.Config.Model != "m" || len(header.Tools) != 1 {
		t.Fatal(header)
	}
	if !HeaderEquals(*header, CanonicalHeader(*header)) {
		t.Fatal("canonical equality")
	}
	_, err = s.Append(EventRequestContext, RequestContext{Provider: "p", Model: "m"}, nil)
	mustOK(t, err)
	if ctx := s.RequestContext(); ctx == nil || ctx.Provider != "p" {
		t.Fatal(ctx)
	}
	history, err := s.ToolHistory()
	mustOK(t, err)
	if len(history.Tools) != 1 || history.Tools[0].Name != "bash" {
		t.Fatal(history)
	}
}

type funcPlugin func(ctx cordis.Context) error

func (funcPlugin) Name() string                                        { return "owner" }
func (f funcPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return f(ctx) }
