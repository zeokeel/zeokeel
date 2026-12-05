// Port of DSH packages/session/session-title/tests/provider.spec.ts.

package sessiontitle

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var providerConfig = configOf(5, 24, 24)

// recorder records provider requests.
type recorder struct {
	mu       sync.Mutex
	requests []SessionTitleProviderRequest
}

func (r *recorder) add(request SessionTitleProviderRequest) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, request)
	return len(r.requests)
}

func (r *recorder) all() []SessionTitleProviderRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]SessionTitleProviderRequest{}, r.requests...)
}

func allSeqs(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
	return &SessionTitleProviderResult{Title: "Unexpected", MessageSeqs: seqsOf(request.Messages)}, nil
}

func TestNoFirstPromptGenerationForAnEmptyForkOrSubagent(t *testing.T) {
	for _, kind := range []string{"fork", "subagent"} {
		t.Run(kind, func(t *testing.T) {
			w := mount(t, providerConfig)
			var calls atomic.Int32
			must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "first", Automatic: AutomaticFirstPrompt,
				Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
					calls.Add(1)
					return allSeqs(request)
				}}))
			source := w.create("empty-source")
			var child *session.Session
			if kind == "fork" {
				child = must(w.sessions.Fork(w.ctx, source, nil, ""))
			} else {
				child = must(w.sessions.Create(w.ctx, "child", &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Origin: session.OriginSubagent, ParentSession: source.ID()}}))
			}
			appendHumanPrompt(child, "First own prompt")
			appendRoute(child, "initial")
			w.settle()
			if calls.Load() != 0 {
				t.Fatal("generated")
			}
		})
	}
}

func TestForksInheritTitlesAndAllPromptsUpdatesLater(t *testing.T) {
	w := mount(t, providerConfig)
	parent := w.create("title-parent")
	turnStart(parent, 1)
	inherited := appendHumanPrompt(parent, "Inherited title prompt")
	w.settle()
	must(parent.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil))
	child := must(w.sessions.Fork(w.ctx, parent, nil, "title-child"))
	if !reflect.DeepEqual(w.titles.Get(child), w.titles.Get(parent)) {
		t.Fatalf("%+v %+v", w.titles.Get(child), w.titles.Get(parent))
	}
	var firstCalls atomic.Int32
	disposeFirst := must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "fork-first", Automatic: AutomaticFirstPrompt,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			firstCalls.Add(1)
			return allSeqs(request)
		}}))
	turnStart(child, 2)
	childMessage := appendHumanPrompt(child, "Child follow-up prompt")
	w.settle()
	appendRoute(child, "initial")
	w.settle()
	if firstCalls.Load() != 0 {
		t.Fatal("first-prompt ran on a fork")
	}
	disposeFirst()
	var allCalls atomic.Int32
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "fork-all", Automatic: AutomaticAllPrompts,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			allCalls.Add(1)
			return &SessionTitleProviderResult{Title: "Fork all prompts", MessageSeqs: seqsOf(request.Messages)}, nil
		}}))
	turnStart(child, 3)
	latest := appendHumanPrompt(child, "Retitle the fork now")
	w.settle()
	appendRoute(child, "change")
	w.settle()
	got := w.titles.Get(child)
	if allCalls.Load() != 1 || got.Title != "Fork all prompts" ||
		!reflect.DeepEqual(got.MessageSeqs, []session.SessionSeq{inherited.Seq, childMessage.Seq, latest.Seq}) ||
		got.Source.Provider != "fork-all" || w.titles.Get(parent).Title != "Inherited title prompt" {
		t.Fatalf("%d %+v", allCalls.Load(), got)
	}
}

func TestFirstPromptProviderRunsOnceAfterTheRoutedRequest(t *testing.T) {
	w := mount(t, providerConfig)
	rec := &recorder{}
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "first-model", Automatic: AutomaticFirstPrompt,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			rec.add(request)
			return &SessionTitleProviderResult{Title: "\x1b[31m  A   model-generated title that is too long  ",
				MessageSeqs: []session.SessionSeq{request.Messages[0].Seq}, Model: &SessionTitleModelIdentity{Provider: "aux-route", Model: "title-model"}}, nil
		}}))
	s := w.create("first-provider")
	turnStart(s, 1)
	first := appendHumanPrompt(s, "Explain asynchronous title generation")
	w.settle()
	if w.titles.Get(s).Source.Kind != SourceFallback {
		t.Fatal("no fallback")
	}
	appendRoute(s, "initial")
	w.settle()
	requests := rec.all()
	if len(requests) != 1 || requests[0].Session != s ||
		!reflect.DeepEqual(requests[0].Messages, []SessionTitleUserMessage{{Seq: first.Seq, Text: "Explain asynchronous title generation"}}) ||
		*requests[0].Route != (SessionTitleModelIdentity{Provider: "main-route", Model: "chat-model"}) {
		t.Fatalf("%+v", requests)
	}
	current := requests[0].CurrentTitle
	if current == nil || current.Source.Kind != SourceFallback || current.EventSeq <= first.Seq {
		t.Fatalf("%+v", current)
	}
	got := w.titles.Get(s)
	if got.Title != "A model-generated title" || got.Source.Provider != "first-model" || *got.Source.Model != (SessionTitleModelIdentity{Provider: "aux-route", Model: "title-model"}) {
		t.Fatalf("%+v", got)
	}
	second := appendHumanPrompt(s, "A later prompt")
	appendRoute(s, "change")
	w.settle()
	if len(rec.all()) != 1 {
		t.Fatal("first-prompt reran")
	}
	must(w.titles.Refresh(s, nil))
	requests = rec.all()
	if len(requests) != 2 || !reflect.DeepEqual(seqsOf(requests[1].Messages), []session.SessionSeq{first.Seq, second.Seq}) {
		t.Fatalf("%+v", requests)
	}
}

func TestCurrentTitleOmittedWhenTheFallbackIsUnderivable(t *testing.T) {
	w := mount(t, configOf(5, 1, 24))
	rec := &recorder{}
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "one-byte", Automatic: AutomaticFirstPrompt,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			rec.add(request)
			return &SessionTitleProviderResult{Title: "Generated", MessageSeqs: seqsOf(request.Messages)}, nil
		}}))
	s := w.create("one-byte")
	turnStart(s, 1)
	appendHumanPrompt(s, "😀 prompt")
	w.settle()
	appendRoute(s, "initial")
	w.settle()
	requests := rec.all()
	if len(requests) != 1 || requests[0].CurrentTitle != nil || w.titles.Get(s).Title != "Generated" {
		t.Fatalf("%+v", requests)
	}
}

func TestEachRevisionSeesTheLatestAcceptedTitle(t *testing.T) {
	w := mount(t, providerConfig)
	rec := &recorder{}
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "current-title", Automatic: AutomaticAllPrompts,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			n := rec.add(request)
			return &SessionTitleProviderResult{Title: fmt.Sprintf("Revision %d", n), MessageSeqs: seqsOf(request.Messages)}, nil
		}}))
	s := w.create("current-title-snapshot")
	turnStart(s, 1)
	first := appendHumanPrompt(s, "First prompt")
	w.settle()
	appendRoute(s, "initial")
	w.settle()
	appendHumanPrompt(s, "Second prompt")
	appendRoute(s, "change")
	w.settle()
	requests := rec.all()
	if len(requests) != 2 || requests[0].CurrentTitle.Source.Kind != SourceFallback ||
		!reflect.DeepEqual(requests[0].CurrentTitle.MessageSeqs, []session.SessionSeq{first.Seq}) ||
		requests[1].CurrentTitle.Title != "Revision 1" || requests[1].CurrentTitle.Source.Provider != "current-title" {
		t.Fatalf("%+v", requests)
	}
}

func TestProviderInputOrderAcrossManyMessages(t *testing.T) {
	w := mount(t, providerConfig)
	s := w.create("chunked-provider-input")
	turnStart(s, 1)
	want := []SessionTitleUserMessage{}
	for index := range 70 {
		text := fmt.Sprintf("Prompt %d", index)
		want = append(want, SessionTitleUserMessage{Seq: appendHumanPrompt(s, text).Seq, Text: text})
	}
	w.settle()
	rec := &recorder{}
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "chunked-provider", Automatic: AutomaticAllPrompts,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			rec.add(request)
			return &SessionTitleProviderResult{Title: "Chunked history", MessageSeqs: seqsOf(request.Messages)}, nil
		}}))
	must(w.titles.Refresh(s, nil))
	if requests := rec.all(); len(requests) != 1 || !reflect.DeepEqual(requests[0].Messages, want) {
		t.Fatalf("%+v", requests)
	}
}

func TestFirstMessageRequestIsCutAtItsWatermark(t *testing.T) {
	w := mount(t, providerConfig)
	rec := &recorder{}
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "watermark-cut", Automatic: AutomaticFirstPrompt,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			rec.add(request)
			return &SessionTitleProviderResult{Title: "Watermarked title", MessageSeqs: seqsOf(request.Messages)}, nil
		}}))
	s := w.create("watermark-cut")
	turnStart(s, 1)
	first := appendHumanPrompt(s, "First prompt")
	w.settle()
	appendHumanPrompt(s, "A newer prompt before the route")
	appendRoute(s, "initial")
	w.settle()
	requests := rec.all()
	if len(requests) != 1 || !reflect.DeepEqual(requests[0].Messages, []SessionTitleUserMessage{{Seq: first.Seq, Text: "First prompt"}}) ||
		w.titles.Get(s).Title != "Watermarked title" {
		t.Fatalf("%+v %+v", requests, w.titles.Get(s))
	}
}

// blockingProvider parks generate until release, recording its signal.
type blockingProvider struct {
	started chan SessionTitleProviderRequest
	release chan *SessionTitleProviderResult
}

func newBlocking() *blockingProvider {
	return &blockingProvider{started: make(chan SessionTitleProviderRequest, 4), release: make(chan *SessionTitleProviderResult, 1)}
}

func (b *blockingProvider) generate(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
	b.started <- request
	return <-b.release, nil
}

func TestSecondProviderRejectedAndDisposalDrainsStaleWork(t *testing.T) {
	w := mount(t, providerConfig)
	blocking := newBlocking()
	dispose := must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "winner", Automatic: AutomaticAllPrompts, Generate: blocking.generate}))
	_, err := w.titles.Register(w.ctx, SessionTitleProvider{ID: "duplicate", Automatic: AutomaticFirstPrompt, Generate: allSeqs})
	wantErr(t, err, "already registered")
	s := w.create("dispose-provider")
	turnStart(s, 1)
	message := appendHumanPrompt(s, "Generate this title")
	w.settle()
	appendRoute(s, "initial")
	request := <-blocking.started
	if request.Signal.Err() != nil {
		t.Fatal("aborted early")
	}
	var disposed atomic.Bool
	done := make(chan struct{})
	go func() { dispose(); disposed.Store(true); close(done) }()
	<-request.Signal.Done()
	if disposed.Load() {
		t.Fatal("disposal settled before the provider drained")
	}
	blocking.release <- &SessionTitleProviderResult{Title: "stale provider result", MessageSeqs: []session.SessionSeq{message.Seq}}
	<-done
	if w.titles.Get(s).Source.Kind != SourceFallback {
		t.Fatalf("%+v", w.titles.Get(s))
	}
	disposeReplacement := must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "replacement", Automatic: AutomaticFirstPrompt, Generate: allSeqs}))
	disposeReplacement()
}

func TestReplacementWhilePreviousDrains(t *testing.T) {
	w := mount(t, providerConfig)
	blocking := newBlocking()
	dispose := must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "retiring", Automatic: AutomaticAllPrompts, Generate: blocking.generate}))
	s := w.create("replace-while-draining")
	turnStart(s, 1)
	message := appendHumanPrompt(s, "Generate this title")
	w.settle()
	appendRoute(s, "initial")
	request := <-blocking.started
	done := make(chan struct{})
	go func() { dispose(); close(done) }()
	<-request.Signal.Done()
	var disposeReplacement func()
	for {
		// The retiring registration flips to closing inside its disposal.
		replacement, err := w.titles.Register(w.ctx, SessionTitleProvider{ID: "replacement", Automatic: AutomaticAllPrompts,
			Generate: func(SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
				return &SessionTitleProviderResult{Title: "replacement", MessageSeqs: []session.SessionSeq{message.Seq}}, nil
			}})
		if err == nil {
			disposeReplacement = replacement
			break
		}
	}
	_, err := w.titles.Register(w.ctx, SessionTitleProvider{ID: "duplicate", Automatic: AutomaticFirstPrompt, Generate: allSeqs})
	wantErr(t, err, `"replacement" is already registered`)
	blocking.release <- &SessionTitleProviderResult{Title: "stale provider result", MessageSeqs: []session.SessionSeq{message.Seq}}
	<-done
	if w.titles.Get(s).Title == "stale provider result" {
		t.Fatal("stale result committed")
	}
	disposeReplacement()
}

func TestSupersededRevisionCannotCommit(t *testing.T) {
	w := mount(t, providerConfig)
	rec := &recorder{}
	firstRelease := make(chan struct{})
	firstStarted := make(chan struct{})
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "all-model", Automatic: AutomaticAllPrompts,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			if rec.add(request) == 1 {
				close(firstStarted)
				<-firstRelease
				return &SessionTitleProviderResult{Title: "Old ignored result", MessageSeqs: seqsOf(request.Messages)}, nil
			}
			return &SessionTitleProviderResult{Title: "Newest complete title", MessageSeqs: seqsOf(request.Messages)}, nil
		}}))
	s := w.create("supersede")
	turnStart(s, 1)
	first := appendHumanPrompt(s, "First prompt")
	w.settle()
	appendRoute(s, "initial")
	<-firstStarted
	second := appendHumanPrompt(s, "Second prompt")
	if rec.all()[0].Signal.Err() == nil {
		t.Fatal("first revision not aborted")
	}
	appendRoute(s, "change")
	for len(rec.all()) < 2 {
		w.titles.mu.Lock()
		w.titles.mu.Unlock()
	}
	close(firstRelease)
	w.settle()
	got := w.titles.Get(s)
	if got.Title != "Newest complete title" || !reflect.DeepEqual(got.MessageSeqs, []session.SessionSeq{first.Seq, second.Seq}) {
		t.Fatalf("%+v", got)
	}
}

func mountWithLlm(t *testing.T) (*world, *llm.LlmRuntime) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	must(root.Plugin(llm.Plugin{}, nil))
	runtime, _ := cordis.Get(root, llm.Key)
	w := &world{ctx: root, logs: &logSink{}}
	must(root.Plugin(session.Plugin{}, nil))
	w.sessions, _ = cordis.Get(root, session.Key)
	must(agenttestMount(root))
	w.mountTitle(t, providerConfig)
	return w, runtime
}

func TestAllPromptsRevisionOnAReusedLoggedHeader(t *testing.T) {
	w, runtime := mountWithLlm(t)
	rec := &recorder{}
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "unchanged-route", Automatic: AutomaticAllPrompts,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			n := rec.add(request)
			return &SessionTitleProviderResult{Title: fmt.Sprintf("Revision %d", n), MessageSeqs: seqsOf(request.Messages)}, nil
		}}))
	s := w.create("unchanged-route")
	turnStart(s, 1)
	must(s.Append(session.EventStepStart, map[string]any{"turn": 1, "step": 1}, nil))
	first := appendHumanPrompt(s, "First routed prompt")
	w.settle()
	appendRoute(s, "initial")
	w.settle()
	must(s.Append(session.EventStepEnd, map[string]any{"turn": 1, "step": 1}, nil))
	must(s.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil))
	turnStart(s, 2)
	must(s.Append(session.EventStepStart, map[string]any{"turn": 2, "step": 1}, nil))
	second := appendHumanPrompt(s, "Second prompt on the same route")
	w.settle()
	runtime.Stream(llm.MarkAgentLoopRequest(&llm.GenerateOptions{Provider: "main-route", Model: "chat-model", Messages: must(s.DeriveMessages()), SessionID: string(s.ID())}))
	w.settle()
	requests := rec.all()
	if len(requests) != 2 || !reflect.DeepEqual(requests[1].Messages, []SessionTitleUserMessage{
		{Seq: first.Seq, Text: "First routed prompt"}, {Seq: second.Seq, Text: "Second prompt on the same route"},
	}) || *requests[1].Route != (SessionTitleModelIdentity{Provider: "main-route", Model: "chat-model"}) {
		t.Fatalf("%+v", requests)
	}
}

func TestIgnoresStreamsThatAreNotAMatchingLoopRequest(t *testing.T) {
	w, runtime := mountWithLlm(t)
	var calls atomic.Int32
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "request-filter", Automatic: AutomaticAllPrompts,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			calls.Add(1)
			return allSeqs(request)
		}}))
	options := func(id string) *llm.GenerateOptions {
		return &llm.GenerateOptions{Provider: "main-route", Model: "chat-model", Messages: []llm.Message{}, SessionID: id}
	}
	runtime.Stream(options(""))
	runtime.Stream(llm.MarkAgentLoopRequest(options("missing")))
	quiet := w.create("quiet")
	runtime.Stream(llm.MarkAgentLoopRequest(options(string(quiet.ID()))))
	pending := w.create("unmatched-boundary")
	turnStart(pending, 1)
	appendHumanPrompt(pending, "Wait for a matching request boundary")
	w.settle()
	runtime.Stream(llm.MarkAgentLoopRequest(options(string(pending.ID()))))
	w.settle()
	if calls.Load() != 0 {
		t.Fatal("generated")
	}
}

func TestAutomaticFailuresAreContainedButRefreshRejects(t *testing.T) {
	w := mount(t, providerConfig)
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "failing", Automatic: AutomaticAllPrompts,
		Generate: func(SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			return nil, errors.New("title backend failed")
		}}))
	s := w.create("failure")
	turnStart(s, 1)
	appendHumanPrompt(s, "Keep a fallback")
	w.settle()
	appendRoute(s, "initial")
	w.settle()
	if w.titles.Get(s).Source.Kind != SourceFallback {
		t.Fatal("no fallback")
	}
	found := false
	for _, warning := range w.logs.snapshot() {
		found = found || strings.Contains(warning, "automatic title generation failed")
	}
	if !found {
		t.Fatalf("%v", w.logs.snapshot())
	}
	_, err := w.titles.Refresh(s, nil)
	wantErr(t, err, "title backend failed")
}
