// Port of DSH packages/session/session-title/tests/service-contracts.spec.ts
// (selected cases; see PARITY.md).

package sessiontitle

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

var contractConfig = configOf(5, 40, 80)

func TestConfigurationRequiresPositiveOrderedLimits(t *testing.T) {
	_, err := NewSessionTitleService(mount(t, nil).ctx, nil)
	wantErr(t, err, "configuration is required")
	_, err = NewSessionTitleService(mount(t, nil).ctx, &Config{FallbackMaxWords: 0, FallbackMaxBytes: 40, MaxTitleBytes: 80})
	wantErr(t, err, "fallbackMaxWords must be a positive integer")
	_, err = NewSessionTitleService(mount(t, nil).ctx, &Config{FallbackMaxWords: 5, FallbackMaxBytes: 81, MaxTitleBytes: 80})
	wantErr(t, err, "fallbackMaxBytes must not exceed maxTitleBytes")
	// The Loader schema rejects a fractional or missing limit.
	if _, err := ConfigSchema.Validate(map[string]any{"fallbackMaxWords": 1.5, "fallbackMaxBytes": 40.0, "maxTitleBytes": 80.0}); err == nil {
		t.Fatal("fractional accepted")
	}
	if _, err := ConfigSchema.Validate(map[string]any{"fallbackMaxBytes": 40.0, "maxTitleBytes": 80.0}); err == nil {
		t.Fatal("missing accepted")
	}
}

func startSession(w *world, id string) *session.Session {
	s := w.create(id)
	turnStart(s, 1)
	return s
}

func TestEmptyInputDetachedAndPreAbortedRefreshes(t *testing.T) {
	fallbackOnly := mount(t, contractConfig)
	if got := must(fallbackOnly.titles.Refresh(fallbackOnly.create("empty-fallback"), nil)); got != nil {
		t.Fatalf("%+v", got)
	}
	w := mount(t, contractConfig)
	var calls atomic.Int32
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "empty-provider", Automatic: AutomaticFirstPrompt,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			calls.Add(1)
			return allSeqs(request)
		}}))
	empty := w.create("empty-provider")
	if got := must(w.titles.Refresh(empty, nil)); got != nil || calls.Load() != 0 {
		t.Fatalf("%+v", got)
	}
	_, err := w.titles.Refresh(must(session.NewSession("detached", nil, nil, nil, nil)), nil)
	wantErr(t, err, "not live in this store")
	cancelled, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("already cancelled"))
	_, err = w.titles.Refresh(empty, cancelled)
	wantErr(t, err, "already cancelled")
}

func TestExplicitGenerationWithoutRouteAndWithCallerSignal(t *testing.T) {
	w := mount(t, contractConfig)
	rec := &recorder{}
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "explicit-no-route", Automatic: AutomaticFirstPrompt,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			rec.add(request)
			return &SessionTitleProviderResult{Title: "Explicit title", MessageSeqs: seqsOf(request.Messages[:1])}, nil
		}}))
	s := startSession(w, "explicit-no-route")
	appendHumanPrompt(s, "Refresh before any request header")
	w.settle()
	got := must(w.titles.Refresh(s, context.Background()))
	requests := rec.all()
	if got.Title != "Explicit title" || requests[0].Route != nil || requests[0].Signal.Err() != nil {
		t.Fatalf("%+v %+v", got, requests)
	}
}

func TestCallerCancellationAndSessionDisposalReachActiveWork(t *testing.T) {
	w := mount(t, contractConfig)
	blocking := newBlocking()
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "caller-cancel", Automatic: AutomaticFirstPrompt, Generate: blocking.generate}))
	s := startSession(w, "caller-cancel")
	message := appendHumanPrompt(s, "Cancel this refresh")
	w.settle()
	caller, cancel := context.WithCancelCause(context.Background())
	outcome := make(chan error, 1)
	go func() { _, err := w.titles.Refresh(s, caller); outcome <- err }()
	request := <-blocking.started
	cancel(errors.New("caller cancelled"))
	blocking.release <- &SessionTitleProviderResult{Title: "ignored", MessageSeqs: []session.SessionSeq{message.Seq}}
	if err := <-outcome; err == nil || err.Error() != "caller cancelled" || request.Signal.Err() == nil {
		t.Fatalf("%v", err)
	}

	w2 := mount(t, contractConfig)
	blocking2 := newBlocking()
	must(w2.titles.Register(w2.ctx, SessionTitleProvider{ID: "session-dispose", Automatic: AutomaticFirstPrompt, Generate: blocking2.generate}))
	disposed := must(w2.sessions.Prepare("session-dispose", nil))
	detach := must(w2.sessions.Enter(disposed))
	if err := w2.sessions.Announce(disposed); err != nil {
		t.Fatal(err)
	}
	turnStart(disposed, 1)
	disposedMessage := appendHumanPrompt(disposed, "Dispose this session")
	w2.settle()
	go func() { _, err := w2.titles.Refresh(disposed, nil); outcome <- err }()
	request = <-blocking2.started
	detach()
	blocking2.release <- &SessionTitleProviderResult{Title: "ignored", MessageSeqs: []session.SessionSeq{disposedMessage.Seq}}
	if err := <-outcome; err == nil || !strings.Contains(err.Error(), "session disposed") || request.Signal.Err() == nil {
		t.Fatalf("%v", err)
	}
}

func TestConcurrentRefreshesShareOneFallback(t *testing.T) {
	w := mount(t, contractConfig)
	seed := must(session.NewSession("fallback-concurrency-seed", nil, nil, nil, nil))
	turnStart(seed, 1)
	source := appendHumanPrompt(seed, "Create exactly one fallback title")
	must(seed.Append(session.EventTurnEnd, map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}, nil))
	s := must(w.sessions.Create(w.ctx, "fallback-concurrency", &session.CreateSessionOptions{Seed: seed.Events()}))
	results := make(chan *SessionTitleSnapshot, 2)
	for range 2 {
		go func() { results <- must(w.titles.Refresh(s, nil)) }()
	}
	first, second := <-results, <-results
	if !reflect.DeepEqual(first, second) || len(titleEvents(s)) != 1 || !reflect.DeepEqual(w.titles.Get(s).MessageSeqs, []session.SessionSeq{source.Seq}) {
		t.Fatalf("%+v %+v", first, second)
	}
	types := []string{}
	for _, event := range s.Events() {
		types = append(types, event.Type)
	}
	if !reflect.DeepEqual(types, []string{"turn/start", "user/message", "turn/end", "session/end-seed", "session/title"}) {
		t.Fatalf("%v", types)
	}
}

func TestNewestOverlappingRefreshWins(t *testing.T) {
	w := mount(t, contractConfig)
	s := startSession(w, "refresh-order")
	source := appendHumanPrompt(s, "Keep the newest explicit refresh")
	w.settle()
	blocking := newBlocking()
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "refresh-order", Automatic: AutomaticFirstPrompt, Generate: blocking.generate}))
	older, newer := make(chan error, 1), make(chan *SessionTitleSnapshot, 1)
	go func() { _, err := w.titles.Refresh(s, nil); older <- err }()
	first := <-blocking.started
	go func() { newer <- must(w.titles.Refresh(s, nil)) }()
	second := <-blocking.started
	if first.Signal.Err() == nil || second.Signal.Err() != nil {
		t.Fatal("signals")
	}
	blocking.release <- &SessionTitleProviderResult{Title: "Obsolete title", MessageSeqs: []session.SessionSeq{source.Seq}}
	blocking.release <- &SessionTitleProviderResult{Title: "Newest explicit title", MessageSeqs: []session.SessionSeq{source.Seq}}
	// Release order across the two parked calls is not deterministic; only the
	// newest revision may commit.
	err := <-older
	got := <-newer
	if err == nil || !strings.Contains(err.Error(), "superseded") {
		t.Fatalf("%v", err)
	}
	if got.Source.Kind != SourceProvider || w.titles.Get(s).Source.Kind != SourceProvider || len(titleEvents(s)) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestServiceUnloadAbortsActiveWorkAndDrains(t *testing.T) {
	w := mount(t, contractConfig)
	blocking := newBlocking()
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "service-unload", Automatic: AutomaticAllPrompts, Generate: blocking.generate}))
	active := startSession(w, "service-unload-active")
	activeMessage := appendHumanPrompt(active, "Active provider work")
	w.settle()
	outcome := make(chan error, 1)
	go func() { _, err := w.titles.Refresh(active, nil); outcome <- err }()
	request := <-blocking.started
	pending := startSession(w, "service-unload-pending")
	appendHumanPrompt(pending, "Pending provider work")
	var disposed atomic.Bool
	done := make(chan struct{})
	go func() { _ = w.fiber.Dispose(); disposed.Store(true); close(done) }()
	<-request.Signal.Done()
	if disposed.Load() {
		t.Fatal("disposed before the provider drained")
	}
	blocking.release <- &SessionTitleProviderResult{Title: "Ignored service abort", MessageSeqs: []session.SessionSeq{activeMessage.Seq}}
	<-done
	if err := <-outcome; err == nil || err.Error() != "session-title service disposed" {
		t.Fatalf("%v", err)
	}
	for _, event := range titleEvents(active) {
		if data := must(session.DecodeData[SessionTitleEventData](event)); data.Title == "Ignored service abort" {
			t.Fatal("committed after unload")
		}
	}
	_, err := w.titles.Refresh(active, nil)
	wantErr(t, err, "session-title service disposed")
}

func TestWarnsWhenADetachedSessionPreventsTheFallback(t *testing.T) {
	w := mount(t, contractConfig)
	s := must(w.sessions.Prepare("fallback-detach", nil))
	detach := must(w.sessions.Enter(s))
	if err := w.sessions.Announce(s); err != nil {
		t.Fatal(err)
	}
	must(session.OnEvent(w.ctx, func(subject *session.Session, event session.SessionEvent) {
		if subject == s && event.Type == session.EventUserMessage {
			detach()
		}
	}))
	turnStart(s, 1)
	appendHumanPrompt(s, "Detach before the fallback microtask")
	w.settle()
	found := false
	for _, warning := range w.logs.snapshot() {
		found = found || strings.Contains(warning, "fallback title update failed")
	}
	if !found || w.titles.Get(s) != nil {
		t.Fatalf("%v", w.logs.snapshot())
	}
}

func TestNoTitleWhenTheByteCapCannotHoldTheFirstCodePoint(t *testing.T) {
	w := mount(t, configOf(5, 1, 2))
	s := startSession(w, "no-code-point")
	appendHumanPrompt(s, "😀")
	w.settle()
	if w.titles.Get(s) != nil || must(w.titles.Refresh(s, nil)) != nil {
		t.Fatal("title present")
	}
}

func TestRejectsMalformedProviderRegistrations(t *testing.T) {
	w := mount(t, contractConfig)
	_, err := w.titles.Register(w.ctx, SessionTitleProvider{ID: "", Automatic: AutomaticFirstPrompt, Generate: allSeqs})
	wantErr(t, err, "id must be a non-empty string")
	_, err = w.titles.Register(w.ctx, SessionTitleProvider{ID: "bad-mode", Automatic: "sometimes", Generate: allSeqs})
	wantErr(t, err, "automatic mode is invalid")
	_, err = w.titles.Register(w.ctx, SessionTitleProvider{ID: "missing-generate", Automatic: AutomaticFirstPrompt})
	wantErr(t, err, "requires generate")
}

func TestDropsAutomaticWorkWhenItsProviderIsDisposedFirst(t *testing.T) {
	w := mount(t, contractConfig)
	var calls atomic.Int32
	dispose := must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "queued-dispose", Automatic: AutomaticAllPrompts,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			calls.Add(1)
			return allSeqs(request)
		}}))
	s := startSession(w, "queued-dispose")
	appendHumanPrompt(s, "Queue provider work")
	w.settle()
	pending := startSession(w, "pending-provider-dispose")
	appendHumanPrompt(pending, "Drop pending provider work")
	dispose()
	must(s.Append(session.EventRequestHeader, map[string]any{"header": map[string]any{"config": map[string]any{"provider": "main", "model": "main"}}, "reason": "initial"}, nil))
	w.settle()
	if calls.Load() != 0 || w.titles.Get(s).Source.Kind != SourceFallback || w.titles.Get(pending).Source.Kind != SourceFallback {
		t.Fatalf("%d", calls.Load())
	}
}

func TestRejectsMalformedProviderResults(t *testing.T) {
	w := mount(t, contractConfig)
	var result atomic.Pointer[SessionTitleProviderResult]
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "invalid-results", Automatic: AutomaticFirstPrompt,
		Generate: func(SessionTitleProviderRequest) (*SessionTitleProviderResult, error) { return result.Load(), nil }}))
	s := startSession(w, "invalid-results")
	first := appendHumanPrompt(s, "First source")
	w.settle()
	second := appendHumanPrompt(s, "Second source")
	w.settle()
	seqs := func(values ...session.SessionSeq) []session.SessionSeq { return values }
	cases := []struct {
		value *SessionTitleProviderResult
		error string
	}{
		{nil, "invalid result"},
		{&SessionTitleProviderResult{Title: "\x1b[31m", MessageSeqs: seqs(first.Seq)}, "empty title"},
		{&SessionTitleProviderResult{Title: "valid"}, "at least one source message"},
		{&SessionTitleProviderResult{Title: "valid", MessageSeqs: seqs(-1)}, "unique, ordered seqs"},
		{&SessionTitleProviderResult{Title: "valid", MessageSeqs: seqs(999)}, "unique, ordered seqs"},
		{&SessionTitleProviderResult{Title: "valid", MessageSeqs: seqs(first.Seq, first.Seq)}, "unique, ordered seqs"},
		{&SessionTitleProviderResult{Title: "valid", MessageSeqs: seqs(second.Seq, first.Seq)}, "unique, ordered seqs"},
		{&SessionTitleProviderResult{Title: "valid", MessageSeqs: seqs(first.Seq), Model: &SessionTitleModelIdentity{Provider: "", Model: "m"}}, "provider result model"},
		{&SessionTitleProviderResult{Title: "valid", MessageSeqs: seqs(first.Seq), Model: &SessionTitleModelIdentity{Provider: "p", Model: ""}}, "provider result model"},
	}
	for _, item := range cases {
		result.Store(item.value)
		_, err := w.titles.Refresh(s, nil)
		wantErr(t, err, item.error)
		if w.titles.Get(s).Source.Kind != SourceFallback {
			t.Fatal("fallback replaced")
		}
	}
}
