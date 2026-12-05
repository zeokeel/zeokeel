// Port of DSH packages/session/session-title/tests/rename.spec.ts.

package sessiontitle

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

func seqsOf(messages []SessionTitleUserMessage) []session.SessionSeq {
	out := []session.SessionSeq{}
	for _, message := range messages {
		out = append(out, message.Seq)
	}
	return out
}

func TestRenameAppendsANormalizedUserTitle(t *testing.T) {
	w := mount(t, baseConfig)
	s := w.create("rename-accept")
	turnStart(s, 1)
	appendHumanPrompt(s, "Original prompt text")
	w.settle()
	accepted := must(w.titles.Rename(s, "  Hand\tpicked   name  "))
	if accepted.Title != "Hand picked name" || len(accepted.MessageSeqs) != 0 || accepted.Source.Kind != SourceUser {
		t.Fatalf("%+v", accepted)
	}
	events := titleEvents(s)
	if encoded := string(must(events[len(events)-1].MarshalJSON())); !containsAll(encoded, `"data":{"title":"Hand picked name","messageSeqs":[],"source":{"kind":"user"}}`) {
		t.Fatal(encoded)
	}
	if FoldSessionTitle(s.Events()).Source != (SessionTitleSource{Kind: SourceUser}) {
		t.Fatal("source")
	}
}

func TestRenameRejectsEmptyTitlesAndDeadSessions(t *testing.T) {
	w := mount(t, baseConfig)
	s := w.create("rename-reject")
	_, err := w.titles.Rename(s, "  \x1b[31m  ")
	var invalid *SessionTitleInvalidError
	if !errors.As(err, &invalid) {
		t.Fatalf("%v", err)
	}
	wantErr(t, err, "visible characters")
	detached := must(session.NewSession("detached", nil, nil, nil, nil))
	_, err = w.titles.Rename(detached, "name")
	wantErr(t, err, "not live in this store")
}

func TestRenamePinsUntilRefreshUnpins(t *testing.T) {
	w := mount(t, baseConfig)
	var calls atomic.Int32
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "pin-provider", Automatic: AutomaticAllPrompts,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			calls.Add(1)
			return &SessionTitleProviderResult{Title: "Provider title", MessageSeqs: seqsOf(request.Messages)}, nil
		}}))
	s := w.create("rename-pin")
	turnStart(s, 1)
	appendHumanPrompt(s, "First prompt")
	w.settle()
	must(w.titles.Rename(s, "Pinned by hand"))
	appendHumanPrompt(s, "Second prompt after the pin")
	w.settle()
	appendRoute(s, "change")
	w.settle()
	if calls.Load() != 0 || w.titles.Get(s).Title != "Pinned by hand" {
		t.Fatalf("%d %+v", calls.Load(), w.titles.Get(s))
	}
	refreshed := must(w.titles.Refresh(s, nil))
	if calls.Load() != 1 || refreshed.Title != "Provider title" || w.titles.Get(s).Source.Kind != SourceProvider {
		t.Fatalf("%d %+v", calls.Load(), refreshed)
	}
}

func TestFallbackOnlyRefreshUnpins(t *testing.T) {
	w := mount(t, baseConfig)
	s := w.create("rename-unpin-fallback")
	turnStart(s, 1)
	appendHumanPrompt(s, "Derivable prompt words")
	w.settle()
	must(w.titles.Rename(s, "Pinned without provider"))
	refreshed := must(w.titles.Refresh(s, nil))
	if refreshed.Title != "Derivable prompt words" || refreshed.Source.Kind != SourceFallback || w.titles.Get(s).Source.Kind != SourceFallback {
		t.Fatalf("%+v", refreshed)
	}
}

func TestRenameSupersedesInFlightGeneration(t *testing.T) {
	w := mount(t, baseConfig)
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	var aborted atomic.Bool
	must(w.titles.Register(w.ctx, SessionTitleProvider{ID: "deferred-provider", Automatic: AutomaticAllPrompts,
		Generate: func(request SessionTitleProviderRequest) (*SessionTitleProviderResult, error) {
			started <- struct{}{}
			<-request.Signal.Done()
			aborted.Store(true)
			<-gate
			return &SessionTitleProviderResult{Title: "Late provider title", MessageSeqs: seqsOf(request.Messages)}, nil
		}}))
	s := w.create("rename-supersede")
	turnStart(s, 1)
	appendHumanPrompt(s, "Prompt that triggers generation")
	appendRoute(s, "change")
	<-started
	must(w.titles.Rename(s, "User wins"))
	close(gate)
	w.settle()
	if !aborted.Load() {
		t.Fatal("not aborted")
	}
	events := titleEvents(s)
	latest := must(session.DecodeData[SessionTitleEventData](events[len(events)-1]))
	if latest.Title != "User wins" || latest.Source.Kind != SourceUser {
		t.Fatalf("%+v", latest)
	}
}

func TestFallbackOnlyRefreshKeepsAnUnderivableUserTitle(t *testing.T) {
	w := mount(t, configOf(5, 3, 80))
	s := w.create("rename-unpin-empty")
	turnStart(s, 1)
	appendHumanPrompt(s, "😀😀")
	w.settle()
	must(w.titles.Rename(s, "Sticky emoji pin"))
	refreshed := must(w.titles.Refresh(s, nil))
	if refreshed.Title != "Sticky emoji pin" || w.titles.Get(s).Source.Kind != SourceUser {
		t.Fatalf("%+v", refreshed)
	}
}
