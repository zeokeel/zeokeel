// Port of DSH packages/compaction/compaction-image-offload/tests/projection.spec.ts
// and the listener contract of tests/image-offload.spec.ts (driven through the
// real `agent/request-error` and `compaction/summary-error` waterfalls; the
// agent-loop and compaction-basic end-to-end cases are listed in PARITY.md).

package compactionimageoffload

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func image(name string) llm.ContentBlock {
	ref := llm.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)),
		MediaType:    "image/png", Bytes: 1, Width: 1, Height: 1,
	}
	if name != "" {
		ref.Name = &name
	}
	return llm.ImageBlock(ref)
}

var appendOp = &session.SurfaceIntent{SurfaceOp: session.AppendOp}

func newSession(t *testing.T, id string, seed []session.SessionEvent, header *session.SessionHeader, inherited *session.SessionLogOffset) *session.Session {
	t.Helper()
	return must(session.NewSession(session.SessionID(id), seed, header, inherited, []*session.SessionMessageProjection{ImageOffloadProjection}))
}

func input(s *session.Session, content ...llm.ContentBlock) session.SessionEvent {
	if len(content) == 0 {
		content = []llm.ContentBlock{image(""), image("")}
	}
	return must(s.Append(session.EventUserMessage, llm.CreateUserMessage(content, llm.MessageSource{Kind: "user"}), appendOp))
}

func marked(s *session.Session) []bool {
	result := []bool{}
	for _, message := range must(s.DeriveMessages()) {
		for _, block := range message.Content {
			if block.Type == llm.BlockImage {
				result = append(result, block.Offloaded)
			}
		}
	}
	return result
}

func offload(s *session.Session, targets ...ImageOffloadTarget) error {
	_, err := s.Append(EventImageOffload, ImageOffloadData{Targets: targets}, nil)
	return err
}

func expectMarked(t *testing.T, s *session.Session, want ...bool) {
	t.Helper()
	if got := marked(s); !reflect.DeepEqual(got, want) {
		t.Fatalf("marked %v want %v", got, want)
	}
}

func TestPreservesMessageIdentityOriginalDataAndDerivedSnapshots(t *testing.T) {
	s := newSession(t, "images", nil, nil, nil)
	source := input(s, llm.TextBlock("before"), image(""), image(""), llm.TextBlock("after"), llm.TextBlock("unchanged"), image(""))
	before := must(s.DeriveMessages())
	if err := offload(s, ImageOffloadTarget{Seq: source.Seq, ImageIndexes: []int{1}}); err != nil {
		t.Fatal(err)
	}
	expectMarked(t, s, false, true, false)
	after := must(s.DeriveMessages())
	if after[0].ID != before[0].ID || !reflect.DeepEqual(after[0], *must(s.DeriveEventMessage(source))) {
		t.Fatal("identity")
	}
	if !reflect.DeepEqual(after[0].Content[0], before[0].Content[0]) || !reflect.DeepEqual(after[0].Content[3], before[0].Content[3]) {
		t.Fatal("unchanged blocks")
	}
	if strings.Contains(string(must(source.MarshalJSON())), "offloaded") || before[0].Content[2].Offloaded {
		t.Fatal("durable source or earlier snapshot changed")
	}
	if !reflect.DeepEqual(s.Surface().Nodes(), []session.SessionSeq{source.Seq}) || s.Surface().ReplaceGeneration() != 0 || s.Surface().ContentGeneration() != 1 {
		t.Fatal("surface")
	}
	events := s.Events()
	if m := must(s.DeriveEventMessage(events[len(events)-1])); m != nil {
		t.Fatal("decision derives a message")
	}
	if err := offload(s, ImageOffloadTarget{Seq: source.Seq, ImageIndexes: []int{0, 2}}); err != nil {
		t.Fatal(err)
	}
	expectMarked(t, s, true, true, true)
	if s.Surface().ContentGeneration() != 2 || reflect.DeepEqual(after[0], must(s.DeriveMessages())[0]) {
		t.Fatal("second decision")
	}
}

func TestReconstructsSelectionsThroughFoldResumeRestoreAndFork(t *testing.T) {
	s := newSession(t, "source", nil, nil, nil)
	source := input(s)
	before := s.Events()
	if err := offload(s, ImageOffloadTarget{Seq: source.Seq, ImageIndexes: []int{0}}); err != nil {
		t.Fatal(err)
	}
	events := s.Events()
	fold := must(session.FoldSurface(events, []*session.SessionMessageProjection{ImageOffloadProjection}))
	if !reflect.DeepEqual(*session.DeriveEventMessage(source, fold.ProjectedMessages), must(s.DeriveMessages())[0]) {
		t.Fatal("fold")
	}
	expectMarked(t, newSession(t, "before", before, nil, nil), false, false)
	expectMarked(t, newSession(t, "resume", events, nil, nil), true, false)
	restored := must(session.RestoreSession(s.ID(), events, s.Header(), 0, session.SeedSharedFrozen, []*session.SessionMessageProjection{ImageOffloadProjection}))
	expectMarked(t, restored, true, false)
	header := s.Header()
	header.ID, header.ParentSession, header.IsSeeded = "child", s.ID(), true
	inherited := session.SessionLogOffset(len(events))
	child := newSession(t, "child", events, &header, &inherited)
	expectMarked(t, child, true, false)
	input(child, image(""))
	expectMarked(t, child, true, false, false)
	expectMarked(t, s, true, false)
}

func TestCountsAllImagesInAToolResultWithoutChangingItsIdentity(t *testing.T) {
	s := newSession(t, "tool", nil, nil, nil)
	message := llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: "shot", Content: []llm.ContentBlock{image(""), image("")}})
	source := must(s.Append(session.EventToolResult, map[string]any{"turn": 1, "step": 1, "message": message}, appendOp))
	if err := offload(s, ImageOffloadTarget{Seq: source.Seq, ImageIndexes: []int{1}}); err != nil {
		t.Fatal(err)
	}
	expectMarked(t, s, false, true)
	if derived := must(s.DeriveEventMessage(source)); !reflect.DeepEqual(derived.Source, message.Source) || derived.ToolCallID != "shot" {
		t.Fatal(derived)
	}
}

func TestRejectsMalformedSelectionsAtAppendAndReplay(t *testing.T) {
	for _, data := range []string{
		`null`, `{}`, `{"targets":[]}`, `{"targets":"bad"}`, `{"targets":[null]}`,
		`{"targets":[{"seq":0,"imageIndexes":[]}]}`,
		`{"targets":[{"seq":0,"imageIndexes":[0],"extra":true}]}`,
		`{"targets":[{"seq":0,"imageIndexes":[0]}],"extra":true}`,
		`{"targets":[{"seq":-1,"imageIndexes":[0]}]}`,
		`{"targets":[{"seq":0,"imageIndexes":[-1]}]}`,
		`{"targets":[{"seq":0,"imageIndexes":[0.5]}]}`,
		`{"targets":[{"seq":0,"imageIndexes":["0"]}]}`,
		`{"targets":[{"seq":0,"imageIndexes":[1,0]}]}`,
		`{"targets":[{"seq":0,"imageIndexes":[0,0]}]}`,
		`{"targets":[{"seq":0,"imageIndexes":[2]}]}`,
		`{"targets":[{"seq":1,"imageIndexes":[0]}]}`,
		`{"targets":[{"seq":0,"imageIndexes":[0]},{"seq":0,"imageIndexes":[1]}]}`,
	} {
		t.Run(data, func(t *testing.T) {
			s := newSession(t, "invalid", nil, nil, nil)
			input(s)
			events := s.Events()
			value := must(sf.ParseJSON([]byte(data)))
			if _, err := s.Append(EventImageOffload, value, nil); err == nil || !strings.Contains(err.Error(), "image/offload") {
				t.Fatalf("append: %v", err)
			}
			candidate := session.SessionEvent{Type: EventImageOffload, Seq: 1, Time: 0, Data: value}
			seed := append(append([]session.SessionEvent(nil), events...), candidate)
			if _, err := session.NewSession("seed", seed, nil, nil, []*session.SessionMessageProjection{ImageOffloadProjection}); err == nil || !strings.Contains(err.Error(), "image/offload") {
				t.Fatalf("seed: %v", err)
			}
			if _, err := session.FoldSurface(seed, []*session.SessionMessageProjection{ImageOffloadProjection}); err == nil || !strings.Contains(err.Error(), "image/offload") {
				t.Fatalf("fold: %v", err)
			}
			if len(s.Events()) != len(events) || s.Surface().ContentGeneration() != 0 {
				t.Fatal("partial application")
			}
			expectMarked(t, s, false, false)
			if err := offload(s, ImageOffloadTarget{Seq: 0, ImageIndexes: []int{1}}); err != nil {
				t.Fatal(err)
			}
			expectMarked(t, s, false, true)
		})
	}
}

func TestRejectsRepeatedOffloadsAndShadowedOrAssistantTargets(t *testing.T) {
	s := newSession(t, "invalid-targets", nil, nil, nil)
	source := input(s)
	if err := offload(s, ImageOffloadTarget{Seq: source.Seq, ImageIndexes: []int{0}}); err != nil {
		t.Fatal(err)
	}
	if err := offload(s, ImageOffloadTarget{Seq: source.Seq, ImageIndexes: []int{0}}); err == nil || !strings.Contains(err.Error(), "already offloaded") {
		t.Fatal(err)
	}
	must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("summary")}, llm.MessageSource{Kind: "user"}),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(source.Seq, source.Seq), SourceEventSeqs: []session.SessionSeq{source.Seq}}))
	if err := offload(s, ImageOffloadTarget{Seq: source.Seq, ImageIndexes: []int{1}}); err == nil || !strings.Contains(err.Error(), "not a current") {
		t.Fatal(err)
	}
	assistant := must(s.Append(session.EventAssistantMessage, map[string]any{
		"turn": 1, "step": 1, "stream": []any{},
		"message": llm.CreateAssistantMessage([]llm.ContentBlock{image("")}, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"}),
	}, appendOp))
	if err := offload(s, ImageOffloadTarget{Seq: assistant.Seq, ImageIndexes: []int{0}}); err == nil || !strings.Contains(err.Error(), "must be user/message") {
		t.Fatal(err)
	}
}

// --- listener contract (tests/image-offload.spec.ts) ---

type harness struct {
	root    cordis.Context
	fiber   *cordis.Fiber
	session *session.Session
	agent   *agenttest.Stub
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(root.Plugin(sessionprojection.Plugin{}, nil))
	must(root.Plugin(&coreagent.Plugin{}, nil))
	must(root.Plugin(session.Plugin{}, nil))
	h := &harness{root: root, fiber: must(root.Plugin(&Plugin{}, nil))}
	if h.fiber.State() != cordis.Active {
		t.Fatal(h.fiber.Error())
	}
	sessions, _ := root.Get(session.Key)
	h.session = must(sessions.Create(root, "offload", nil))
	h.agent = agenttest.WithSession(root, h.session)
	return h
}

func offloadRequired(count int) llm.LlmFailure {
	return llm.LlmFailure{Message: "request images exceed the route budget", Code: llm.ImageOffloadRequiredCode, OffloadImages: &count}
}

// requestError runs the `agent/request-error` waterfall; delegated reports
// whether the failure reached the terminal default.
func (h *harness) requestError(c context.Context, failure llm.LlmFailure) (action *coreagent.RequestErrorAction, delegated bool, err error) {
	action, err = coreagent.Waterfall(coreagent.AgentEvents(h.root, h.agent, nil), c, coreagent.EventRequestError,
		coreagent.RequestErrorPayload{Failure: failure}, func(context.Context) (*coreagent.RequestErrorAction, error) {
			delegated = true
			return nil, nil
		})
	return action, delegated, err
}

func (h *harness) decisions() []ImageOffloadData {
	var out []ImageOffloadData
	for _, event := range h.session.Events() {
		if event.Type == EventImageOffload {
			var data ImageOffloadData
			_ = event.DecodeData(&data)
			out = append(out, data)
		}
	}
	return out
}

func offloadedNames(messages []llm.Message) []string {
	names := []string{}
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == llm.BlockImage && block.Offloaded {
				names = append(names, *block.Image.Name)
			}
		}
	}
	return names
}

func TestLogsOneExactImageSelectionWithoutReplacingTheMessage(t *testing.T) {
	h := newHarness(t)
	original := input(h.session, image("a"), image("b"), image("c"))
	action, delegated, err := h.requestError(context.Background(), offloadRequired(2))
	if err != nil || delegated || action == nil || action.Kind != "retry" {
		t.Fatal(action, delegated, err)
	}
	if got := h.decisions(); !reflect.DeepEqual(got, []ImageOffloadData{{Targets: []ImageOffloadTarget{{Seq: original.Seq, ImageIndexes: []int{0, 1}}}}}) {
		t.Fatal(got)
	}
	if names := offloadedNames(must(h.session.DeriveMessages())); !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Fatal(names)
	}
	durable, _ := h.session.EventAt(original.Seq)
	if strings.Contains(string(must(durable.MarshalJSON())), "offloaded") || h.session.Surface().ReplaceGeneration() != 0 {
		t.Fatal("durable message changed")
	}
}

func TestCountsTheAdapterPrefixInRequestOrderAfterASurfaceReplacement(t *testing.T) {
	h := newHarness(t)
	s := h.session
	must(s.Append(session.EventAssistantMessage, map[string]any{"turn": 0, "step": 0, "stream": []any{},
		"message": llm.CreateAssistantMessage([]llm.ContentBlock{}, llm.AssistantProviderMetadata{Provider: "mock", Model: "mock"})}, appendOp))
	first := input(s, image("first"))
	input(s, image("second"))
	must(s.Append(session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{image("replacement")}, llm.MessageSource{Kind: "user"}),
		&session.SurfaceIntent{SurfaceOp: session.ReplaceOp(first.Seq, first.Seq), SourceEventSeqs: []session.SessionSeq{first.Seq}}))
	if _, _, err := h.requestError(context.Background(), offloadRequired(2)); err != nil {
		t.Fatal(err)
	}
	if got := h.decisions(); !reflect.DeepEqual(got, []ImageOffloadData{{Targets: []ImageOffloadTarget{{Seq: 3, ImageIndexes: []int{0}}, {Seq: 2, ImageIndexes: []int{0}}}}}) {
		t.Fatal(got)
	}
	if names := offloadedNames(must(s.DeriveMessages())); !reflect.DeepEqual(names, []string{"replacement", "second"}) {
		t.Fatal(names)
	}
}

func TestAdvancesAcrossConsecutiveFailures(t *testing.T) {
	h := newHarness(t)
	input(h.session, image("first"), image("second"), image("third"))
	for range 2 {
		if _, delegated, err := h.requestError(context.Background(), offloadRequired(1)); err != nil || delegated {
			t.Fatal(delegated, err)
		}
	}
	got := h.decisions()
	if len(got) != 2 || !reflect.DeepEqual(got[0].Targets[0].ImageIndexes, []int{0}) || !reflect.DeepEqual(got[1].Targets[0].ImageIndexes, []int{1}) {
		t.Fatal(got)
	}
	if h.session.Surface().ReplaceGeneration() != 0 || h.session.Surface().ContentGeneration() != 2 {
		t.Fatal("surface")
	}
}

func TestLeavesOtherFailuresAndExhaustedImagesToDownstreamRecovery(t *testing.T) {
	h := newHarness(t)
	input(h.session, llm.TextBlock("no images"))
	if _, delegated, err := h.requestError(context.Background(), llm.LlmFailure{Message: "provider outage", Code: "SERVER"}); err != nil || !delegated {
		t.Fatal(delegated, err)
	}
	if _, delegated, err := h.requestError(context.Background(), offloadRequired(1)); err != nil || !delegated {
		t.Fatal(delegated, err)
	}
	if _, delegated, _ := h.requestError(context.Background(), llm.LlmFailure{Message: "no count", Code: llm.ImageOffloadRequiredCode}); !delegated {
		t.Fatal("missing count not delegated")
	}
	if len(h.decisions()) != 0 {
		t.Fatal(h.decisions())
	}
}

func TestCancelledRequestRecordsNothing(t *testing.T) {
	h := newHarness(t)
	input(h.session, image("original"))
	c, cancel := context.WithCancel(context.Background())
	cancel()
	if _, delegated, _ := h.requestError(c, offloadRequired(1)); !delegated || len(h.decisions()) != 0 {
		t.Fatal(delegated, h.decisions())
	}
}

func TestSummaryErrorRecovery(t *testing.T) {
	h := newHarness(t)
	for _, failure := range []error{errors.New("summary failed"), llm.NewLlmError("no count", llm.ImageOffloadRequiredCode, nil)} {
		if recoverSummary(t, h.root, compaction.SummaryErrorPayload{Session: h.session, Error: failure}) {
			t.Fatal("recovered an unhandled error")
		}
	}
	outside := input(h.session, image("outside"))
	selected := input(h.session, image("first"), image("second"))
	count := 1
	failure := llm.NewLlmError("summary budget exceeded", llm.ImageOffloadRequiredCode, &llm.LlmErrorOptions{OffloadImages: &count})
	payload := compaction.SummaryErrorPayload{Session: h.session, SourceEventSeqs: []session.SessionSeq{selected.Seq}, Error: failure}
	for range 2 {
		if !recoverSummary(t, h.root, payload) {
			t.Fatal("not recovered")
		}
	}
	if recoverSummary(t, h.root, payload) {
		t.Fatal("recovered after exhausting the selected span")
	}
	got := h.decisions()
	if len(got) != 2 || got[0].Targets[0].Seq != selected.Seq || got[1].Targets[0].ImageIndexes[0] != 1 {
		t.Fatal(got)
	}
	if names := offloadedNames(must(h.session.DeriveMessages())); !reflect.DeepEqual(names, []string{"first", "second"}) || outside.Seq == selected.Seq {
		t.Fatal(names)
	}
	c, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("compaction aborted")
	cancel(reason)
	third := input(h.session, image("third"))
	// DSH `signal?.throwIfAborted()` rejects with the abort reason.
	if recovered, err := compaction.RecoverSummaryError(h.root, compaction.SummaryErrorPayload{Session: h.session, SourceEventSeqs: []session.SessionSeq{third.Seq}, Error: failure, Signal: c}); recovered || err != reason {
		t.Fatal(recovered, err)
	}
	if len(h.decisions()) != 2 {
		t.Fatal("decision recorded after cancellation")
	}
}

func TestRemovesTheRecoveryListenersWhenDisposed(t *testing.T) {
	h := newHarness(t)
	input(h.session, image("a"))
	if err := h.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, delegated, _ := h.requestError(context.Background(), offloadRequired(1)); !delegated {
		t.Fatal("listener survived disposal")
	}
	count := 1
	failure := llm.NewLlmError("summary budget exceeded", llm.ImageOffloadRequiredCode, &llm.LlmErrorOptions{OffloadImages: &count})
	if recoverSummary(t, h.root, compaction.SummaryErrorPayload{Session: h.session, SourceEventSeqs: h.session.Surface().Nodes(), Error: failure}) {
		t.Fatal("summary listener survived disposal")
	}
	if len(h.decisions()) != 0 {
		t.Fatal(h.decisions())
	}
}

func recoverSummary(t *testing.T, ctx cordis.Context, payload compaction.SummaryErrorPayload) bool {
	t.Helper()
	recovered, err := compaction.RecoverSummaryError(ctx, payload)
	if err != nil {
		t.Fatal(err)
	}
	return recovered
}
