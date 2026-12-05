// Port of DSH packages/compaction/compaction/tests/compaction.spec.ts and
// tests/tool-pairing.spec.ts.

package compaction

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func zero() *int { z := 0; return &z }

// stubEngine is a trivial concrete CompactionEngine honoring the contract.
type stubEngine struct{ lastSignal context.Context }

func (s *stubEngine) CompactIfNeeded(_ CompactionAgentContext, _ CompactionTrigger, signal context.Context) (*CompactionResult, error) {
	s.lastSignal = signal
	return nil, nil
}

func (s *stubEngine) CompactNow(_ ManualCompactAgentContext, signal context.Context, _ commands.CommandId) (*CompactionResult, error) {
	s.lastSignal = signal
	return nil, nil
}

func (s *stubEngine) CompactRegion(start, end session.SessionSeq, agent CompactionAgentContext, signal context.Context) (CompactionResult, error) {
	s.lastSignal = signal
	sess := agent.Session
	summary := []llm.ContentBlock{llm.TextBlock("stub")}
	surface := sess.Surface().Nodes()
	startIndex, endIndex := indexOf(surface, start), indexOf(surface, end)
	if startIndex < 0 || endIndex < startIndex {
		return CompactionResult{}, errors.New("stub compact range is invalid")
	}
	shadowed := append([]session.SessionSeq(nil), surface[startIndex:endIndex+1]...)
	id := CompactionId("stub-compaction")
	startEvent := must(sess.Append(EventStart, StartData{CompactionID: id, Turn: zero()}, nil))
	summaryEvent := must(sess.Append(EventSummary, SummaryData{
		CompactionID: id, Summary: summary, ShadowedRange: ShadowedRange{start, end}, ShadowedSeqs: shadowed,
		Provider: "mock", Model: "stub",
	}, nil))
	sources := append([]session.SessionSeq{startEvent.Seq, summaryEvent.Seq}, shadowed...)
	must(sess.Append(session.EventUserMessage, llm.CreateUserMessage(summary, CompactCheckpointSource(id, "")),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(start, end), SourceEventSeqs: sources}))
	endEvent := must(sess.Append(EventEnd, EndData{CompactionID: id, Turn: zero()}, nil))
	return CompactionResult{
		CompactionID: id, StartSeq: startEvent.Seq, SummarySeq: summaryEvent.Seq, EndSeq: endEvent.Seq,
		Summary: summary, ShadowedRange: ShadowedRange{start, end}, ShadowedSeqs: shadowed,
	}, nil
}

func indexOf(nodes []session.SessionSeq, seq session.SessionSeq) int {
	for i, node := range nodes {
		if node == seq {
			return i
		}
	}
	return -1
}

type enginePlugin struct{ engine *stubEngine }

func (enginePlugin) Name() string { return "stub-compaction" }
func (p enginePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, CompactionEngine(p.engine))
	return err
}

func newSession(t *testing.T, id string) *session.Session {
	return must(session.NewSession(session.SessionID(id), nil, nil, nil, nil))
}

var appendSurface = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

func userMessage(s *session.Session, text string, source llm.MessageSource) session.SessionEvent {
	return must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, source), appendSurface))
}

func TestRegistersAndUnregistersCtxCompaction(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	engine := &stubEngine{}
	fiber := must(root.Plugin(enginePlugin{engine}, nil))
	if got, ok := root.Get(Key); !ok || got != CompactionEngine(engine) {
		t.Fatal("ctx.compaction not provided")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Get(Key); ok {
		t.Fatal("ctx.compaction survives dispose")
	}
}

func TestAbstractContractAndSignals(t *testing.T) {
	engine := &stubEngine{}
	s := newSession(t, "s")
	agent := CompactionAgentContext{Session: s}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	if result, _ := engine.CompactIfNeeded(agent, TriggerPressure, signal); result != nil {
		t.Fatal(result)
	}
	manual := ManualCompactAgentContext{CompactionAgentContext: agent, RunMaintenance: func(task func(context.Context) (any, error)) (any, error) {
		return task(context.Background())
	}}
	if result, _ := engine.CompactNow(manual, signal, ""); result != nil || engine.lastSignal != signal {
		t.Fatal(result)
	}
	original := userMessage(s, "original", llm.MessageSource{Kind: "user"})
	must(engine.CompactRegion(original.Seq, original.Seq, CompactionAgentContext{Session: s, Options: CompactionAgentOptions{Model: "m"}}, signal))
	if engine.lastSignal != signal {
		t.Fatal("signal not threaded")
	}
	other := context.Background()
	must(engine.CompactIfNeeded(agent, TriggerContextOverflow, other))
	if engine.lastSignal != other {
		t.Fatal("signal not threaded")
	}
}

func TestCompactionEventsAreLogOnly(t *testing.T) {
	engine := &stubEngine{}
	s := newSession(t, "s")
	original := userMessage(s, "original", llm.MessageSource{Kind: "user"})
	result := must(engine.CompactRegion(original.Seq, original.Seq, CompactionAgentContext{Session: s, Options: CompactionAgentOptions{Model: "m"}}, nil))
	var kinds []string
	var checkpoint *llm.Message
	for _, event := range s.SnapshotEvents(0, -1) {
		if event.Type == EventStart && event.SurfaceOp != nil {
			t.Fatal("compaction/start carries a surfaceOp")
		}
		if len(event.Type) > 11 && event.Type[:11] == "compaction/" {
			kinds = append(kinds, event.Type)
		}
		if event.Type == session.EventUserMessage {
			message := must(session.DecodeData[llm.Message](event))
			if IsCompactCheckpointSource(message.Source) {
				checkpoint = &message
			}
		}
	}
	if !reflect.DeepEqual(kinds, []string{EventStart, EventSummary, EventEnd}) {
		t.Fatal(kinds)
	}
	if result.SummarySeq <= result.StartSeq || result.EndSeq <= result.SummarySeq ||
		result.ShadowedRange != (ShadowedRange{original.Seq, original.Seq}) ||
		!reflect.DeepEqual(result.ShadowedSeqs, []session.SessionSeq{original.Seq}) {
		t.Fatal(result)
	}
	if checkpoint == nil {
		t.Fatal("no checkpoint")
	}
	got := string(must(json.Marshal(checkpoint.Source)))
	want := string(must(json.Marshal(CompactCheckpointSource(result.CompactionID, ""))))
	if got != want || got != `{"kind":"compact-checkpoint","compactionId":"stub-compaction"}` {
		t.Fatal(got, want)
	}
	decoded, ok := DecodeCompactCheckpointSource(checkpoint.Source)
	if !ok || decoded.CompactionID != "stub-compaction" {
		t.Fatal(decoded)
	}
	withCommand := string(must(json.Marshal(CompactCheckpointSource("c", "cmd"))))
	if withCommand != `{"kind":"compact-checkpoint","compactionId":"c","sourceCommandId":"cmd"}` {
		t.Fatal(withCommand)
	}
	if IsCompactCheckpointSource(llm.MessageSource{Kind: "other"}) || IsCompactCheckpointSource(llm.MessageSource{Kind: "user"}) {
		t.Fatal("predicate too wide")
	}
}

func TestEventPayloadShapes(t *testing.T) {
	start := string(must(json.Marshal(StartData{CompactionID: "c", Turn: nil})))
	if start != `{"compactionId":"c","turn":null}` {
		t.Fatal(start)
	}
	message := "boom"
	end := string(must(json.Marshal(EndData{CompactionID: "c", SourceCommandID: "cmd", Turn: zero(), Error: &message})))
	if end != `{"compactionId":"c","sourceCommandId":"cmd","turn":0,"error":"boom"}` {
		t.Fatal(end)
	}
}

func TestManualCompactionError(t *testing.T) {
	cause := errors.New("cause")
	err := error(NewManualCompactionError(ErrBusy, "busy", cause))
	found, ok := AsManualCompactionError(err)
	if !ok || found.Code != ErrBusy || found.Name() != "ManualCompactionError" || !errors.Is(err, cause) {
		t.Fatal(err)
	}
}

func TestSummaryErrorWaterfall(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if recovered, err := RecoverSummaryError(root, SummaryErrorPayload{}); recovered || err != nil {
		t.Fatal("recovered without listeners", err)
	}
	var seen []session.SessionSeq
	must(OnSummaryError(root, func(payload SummaryErrorPayload, next func() (bool, error)) (bool, error) {
		seen = payload.SourceEventSeqs
		return true, nil
	}))
	if recovered, err := RecoverSummaryError(root, SummaryErrorPayload{SourceEventSeqs: []session.SessionSeq{3}}); !recovered || err != nil || len(seen) != 1 {
		t.Fatal(seen, err)
	}
	// A throwing listener rejects the dispatch through earlier listeners' next.
	other := cordis.Root()
	t.Cleanup(func() { _ = other.DisposeAll() })
	failure := errors.New("aborted")
	var forwarded error
	must(OnSummaryError(other, func(_ SummaryErrorPayload, next func() (bool, error)) (bool, error) {
		recovered, err := next()
		forwarded = err
		return recovered, err
	}))
	must(OnSummaryError(other, func(SummaryErrorPayload, func() (bool, error)) (bool, error) {
		return false, failure
	}))
	if recovered, err := RecoverSummaryError(other, SummaryErrorPayload{}); recovered || err != failure || forwarded != failure {
		t.Fatal(recovered, err, forwarded)
	}
}

// --- tool-pairing.spec.ts ---

func modelSource() llm.AssistantProviderMetadata {
	return llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"}
}

func assistantCalls(s *session.Session, turn int, ids ...string) {
	var blocks []llm.ContentBlock
	for _, id := range ids {
		blocks = append(blocks, llm.ToolCallBlock(llm.ToolCallID(id), "bash", "{}"))
	}
	must(s.Append(session.EventAssistantMessage, session.AssistantMessageData{
		Turn: turn, Step: 1, Stream: []llm.AssistantStreamRecord{}, Message: llm.CreateAssistantMessage(blocks, modelSource()),
	}, appendSurface))
}

func toolResult(s *session.Session, turn int, id string) {
	must(s.Append(session.EventToolResult, session.ToolResultData{
		Turn: turn, Step: 1, Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: llm.ToolCallID(id), Content: []llm.ContentBlock{}}),
	}, appendSurface))
}

func seqOf(s *session.Session, kind string, nth int) session.SessionSeq {
	for _, event := range s.SnapshotEvents(0, -1) {
		if event.Type == kind {
			if nth == 0 {
				return event.Seq
			}
			nth--
		}
	}
	panic("no " + kind)
}

func before(s PairingSession, seq session.SessionSeq) bool {
	return must(ToolPairingBalancedBefore(s, seq))
}
func after(s PairingSession, seq session.SessionSeq) bool {
	return must(ToolPairingBalancedAfter(s, seq))
}

func closedToolStep(t *testing.T) *session.Session {
	s := newSession(t, "closed-tool-step")
	userMessage(s, "go", llm.MessageSource{Kind: "user"})
	assistantCalls(s, 1, "c1")
	toolResult(s, 1, "c1")
	return s
}

func TestClassifiesClosedAndOpenSteps(t *testing.T) {
	closed := closedToolStep(t)
	user, assistant, result := seqOf(closed, "user/message", 0), seqOf(closed, "assistant/message", 0), seqOf(closed, "tool/result", 0)
	got := []bool{before(closed, user), after(closed, user), before(closed, assistant), after(closed, assistant), before(closed, result), after(closed, result)}
	if !reflect.DeepEqual(got, []bool{true, true, true, false, false, true}) {
		t.Fatal(got)
	}
	open := newSession(t, "open-tool-step")
	assistantCalls(open, 1, "open")
	if after(open, open.Surface().Nodes()[0]) {
		t.Fatal("open step balanced")
	}
}

func TestMultipleCallsNeedEveryResult(t *testing.T) {
	s := newSession(t, "multiple-calls")
	assistantCalls(s, 1, "c1", "c2")
	toolResult(s, 1, "c1")
	toolResult(s, 1, "c2")
	if after(s, seqOf(s, "tool/result", 0)) || !after(s, seqOf(s, "tool/result", 1)) {
		t.Fatal("multiple-call balance")
	}
}

func TestNeutralNodes(t *testing.T) {
	mid := newSession(t, "neutral-mid-step")
	assistantCalls(mid, 1, "c1")
	userMessage(mid, "background update", llm.MessageSource{Kind: "test"})
	toolResult(mid, 1, "c1")
	user := seqOf(mid, "user/message", 0)
	if before(mid, user) || after(mid, user) {
		t.Fatal("mid-step neutral node balanced")
	}
	free := newSession(t, "neutral-free")
	userMessage(free, "idle injection", llm.MessageSource{Kind: "user"})
	user = seqOf(free, "user/message", 0)
	if !before(free, user) || !after(free, user) {
		t.Fatal("free node unbalanced")
	}
}

var notFound = regexp.MustCompile(`surface seq .* not found`)

func TestRebuildsAfterReplace(t *testing.T) {
	s := closedToolStep(t)
	staleTail := seqOf(s, "tool/result", 0)
	if !after(s, staleTail) {
		t.Fatal("tail unbalanced")
	}
	nodes := s.Surface().Nodes()
	must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("checkpoint")}, CompactCheckpointSource("tool-pairing-compaction", "")),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(nodes[0], nodes[len(nodes)-1]), SourceEventSeqs: nodes}))
	checkpoint := s.Surface().Nodes()[0]
	if !before(s, checkpoint) || !after(s, checkpoint) {
		t.Fatal("checkpoint unbalanced")
	}
	if _, err := ToolPairingBalancedBefore(s, staleTail); err == nil || !notFound.MatchString(err.Error()) {
		t.Fatal(err)
	}
	if _, err := ToolPairingBalancedAfter(s, staleTail); err == nil || !notFound.MatchString(err.Error()) {
		t.Fatal(err)
	}
}

func TestRejectsMissingSeqs(t *testing.T) {
	s := newSession(t, "missing-membership")
	if _, err := ToolPairingBalancedBefore(s, 999); err == nil || err.Error() != "tool-pairing balance: surface seq 999 not found" {
		t.Fatal(err)
	}
	if _, err := ToolPairingBalancedAfter(s, 999); err == nil || err.Error() != "tool-pairing balance: surface seq 999 not found" {
		t.Fatal(err)
	}
	userMessage(s, "first node after empty cache", llm.MessageSource{Kind: "user"})
	if !after(s, s.Surface().Nodes()[0]) {
		t.Fatal("unbalanced")
	}
}

// fakeSurface / fakeSession are the spec's hand-built `{ surface, eventAt }`.
type fakeSurface struct {
	nodes      *[]session.SessionSeq
	generation *int
}

func (f fakeSurface) Nodes() []session.SessionSeq {
	return append([]session.SessionSeq(nil), *f.nodes...)
}
func (fakeSurface) SystemNodes() []session.SystemSurfaceNode { return nil }
func (f fakeSurface) ReplaceGeneration() int                 { return *f.generation }
func (fakeSurface) ContentGeneration() int                   { return 0 }

type fakeSession struct {
	events     []session.SessionEvent
	nodes      []session.SessionSeq
	generation int
	reads      int
	shift      bool
}

func (f *fakeSession) Surface() session.SessionSurface {
	return fakeSurface{&f.nodes, &f.generation}
}

func (f *fakeSession) EventAt(seq session.SessionSeq) (session.SessionEvent, bool) {
	f.reads++
	if int(seq) >= len(f.events) {
		return session.SessionEvent{}, false
	}
	event := f.events[seq]
	if f.shift {
		event.Seq = 99
	}
	return event, true
}

func (f *fakeSession) push(t *testing.T, kind string, data any, surface bool) {
	raw := must(json.Marshal(data))
	event := session.SessionEvent{Type: kind, Seq: session.SessionSeq(len(f.events)), Data: must(sf.ParseJSON(raw))}
	f.events = append(f.events, event)
	if surface {
		f.nodes = append(f.nodes, event.Seq)
	}
}

func userData(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "user"})
}

func assistantData(turn int, id string) session.AssistantMessageData {
	return session.AssistantMessageData{Turn: turn, Step: 1, Stream: []llm.AssistantStreamRecord{},
		Message: llm.CreateAssistantMessage([]llm.ContentBlock{llm.ToolCallBlock(llm.ToolCallID(id), "one", "{}")}, modelSource())}
}

func resultData(turn int, id string) session.ToolResultData {
	return session.ToolResultData{Turn: turn, Step: 1, Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: llm.ToolCallID(id), Content: []llm.ContentBlock{}})}
}

func TestCacheRefresh(t *testing.T) {
	f := &fakeSession{}
	f.push(t, "user/message", userData("user"), true)
	f.push(t, "assistant/message", assistantData(1, "c1"), true)
	f.push(t, "tool/result", resultData(1, "c1"), true)
	check := func(got, want bool, reads int) {
		t.Helper()
		if got != want || f.reads != reads {
			t.Fatal(got, f.reads, reads)
		}
	}
	check(after(f, f.nodes[2]), true, 3)
	check(before(f, f.nodes[0]), true, 3)
	check(after(f, f.nodes[1]), false, 3)
	f.push(t, "turn/end", map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, false)
	check(after(f, f.nodes[2]), true, 3)
	f.push(t, "user/message", userData("tail"), true)
	check(after(f, f.nodes[3]), true, 4)
	f.push(t, "assistant/message", assistantData(2, "c2"), true)
	f.push(t, "tool/result", resultData(2, "c2"), true)
	check(after(f, f.nodes[5]), true, 6)
	f.push(t, "user/message", userData("replacement"), false)
	f.nodes = []session.SessionSeq{7}
	f.generation++
	check(after(f, f.nodes[0]), true, 7)
}

func TestRebuildsWhenSameGenerationShrinks(t *testing.T) {
	f := &fakeSession{}
	f.push(t, "user/message", userData(""), true)
	f.push(t, "user/message", userData(""), true)
	if !after(f, f.nodes[1]) {
		t.Fatal("unbalanced")
	}
	f.nodes = f.nodes[:1]
	if !after(f, f.nodes[0]) {
		t.Fatal("unbalanced")
	}
}

func TestCorruptSurfaces(t *testing.T) {
	orphan := newSession(t, "orphan-rebuild")
	toolResult(orphan, 1, "orphan")
	noCall := regexp.MustCompile(`no matching tool-call`)
	if _, err := ToolPairingBalancedAfter(orphan, orphan.Surface().Nodes()[0]); err == nil || !noCall.MatchString(err.Error()) {
		t.Fatal(err)
	}

	tail := newSession(t, "orphan-tail")
	userMessage(tail, "safe head", llm.MessageSource{Kind: "user"})
	if !after(tail, tail.Surface().Nodes()[0]) {
		t.Fatal("head unbalanced")
	}
	toolResult(tail, 1, "orphan")
	for range 2 {
		if _, err := ToolPairingBalancedAfter(tail, tail.Surface().Nodes()[1]); err == nil || !noCall.MatchString(err.Error()) {
			t.Fatal(err)
		}
	}

	noEvent := regexp.MustCompile(`no matching session event`)
	missing := &fakeSession{}
	missing.push(t, "user/message", userData(""), false)
	missing.nodes = []session.SessionSeq{1}
	if _, err := ToolPairingBalancedBefore(missing, 1); err == nil || !noEvent.MatchString(err.Error()) {
		t.Fatal(err)
	}
	mismatched := &fakeSession{shift: true}
	mismatched.push(t, "user/message", userData(""), true)
	if _, err := ToolPairingBalancedBefore(mismatched, 0); err == nil || !noEvent.MatchString(err.Error()) {
		t.Fatal(err)
	}
}
