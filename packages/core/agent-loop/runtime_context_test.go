// Port of DSH packages/core/agent-loop/tests/runtime-context.spec.ts.

package agentloop

import (
	"encoding/json"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

const (
	rcInitial = "<system-reminder>\nThe following information describes your current session:\n\nretained\n</system-reminder>"
	rcUpdated = "<system-reminder>\nThe following information describes your current session. It replaces earlier versions of this context, including any retained in conversation summaries.\n\nnext\n</system-reminder>"
	rcCleared = "<system-reminder>\nCurrent runtime context: none. Earlier runtime-context snapshots no longer apply.\n</system-reminder>"
)

func rcSections(text string) []llm.ContextSnapshotSection {
	return []llm.ContextSnapshotSection{{Name: "sandbox:policy", Text: text}}
}

func rcHarness(t *testing.T) (cordis.Context, *session.SessionStore, *session.Session) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, pluginEntry{session.Plugin{}, nil})
	store, _ := cordis.Get(root, session.Key)
	s, err := store.Create(root, "runtime-context-replay", nil)
	if err != nil {
		t.Fatal(err)
	}
	return root, store, s
}

// contextMessage builds an owned message; sections nil omits the structured
// contributions (an older message).
func contextMessage(text string, sections []llm.ContextSnapshotSection) llm.Message {
	raw := json.RawMessage(`{"kind":"runtime-context"}`)
	if sections != nil {
		raw, _ = json.Marshal(runtimeContextSource{Kind: SourceRuntimeContext, Form: llm.ContextFormSnapshot, Sections: sections})
	}
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: SourceRuntimeContext, Raw: raw})
}

func summaryMessage(text string) llm.Message {
	return llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: "test-compaction", Raw: json.RawMessage(`{"kind":"test-compaction"}`)})
}

func appendMessage(t *testing.T, s *session.Session, message llm.Message) session.SessionEvent {
	t.Helper()
	event, err := s.Append(session.EventUserMessage, message, appendIntent)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func replaceWith(t *testing.T, s *session.Session, seq session.SessionSeq, message llm.Message) {
	t.Helper()
	if _, err := s.Append(session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.ReplaceOp(seq, seq), SourceEventSeqs: []session.SessionSeq{seq}}); err != nil {
		t.Fatal(err)
	}
}

func projection(t *testing.T, ctx cordis.Context, s *session.Session) *RuntimeContextProjection {
	t.Helper()
	p, err := NewRuntimeContextProjection(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func textOf(message *llm.Message) string {
	if message == nil {
		return "<nil>"
	}
	return message.Content[0].Text
}

func TestRestoresTheLatestVisibleOwnedSnapshotAndIgnoresOtherSessions(t *testing.T) {
	ctx, store, s := rcHarness(t)
	appendMessage(t, s, contextMessage(rcInitial, rcSections("retained")))
	shadowed := appendMessage(t, s, contextMessage("shadowed", nil))
	replaceWith(t, s, shadowed.Seq, summaryMessage("summary"))

	p := projection(t, ctx, s)
	if got := p.Project(rcSections("retained")); got != nil {
		t.Fatalf("retained %q", textOf(got))
	}
	next := p.Project(rcSections("next"))
	if textOf(next) != rcUpdated {
		t.Fatalf("next %q", textOf(next))
	}
	encoded, _ := json.Marshal(next.Source)
	if string(encoded) != `{"kind":"runtime-context","form":"snapshot","sections":[{"name":"sandbox:policy","text":"next"}]}` {
		t.Fatalf("source %s", encoded)
	}
	other, err := store.Create(ctx, "runtime-context-other", nil)
	if err != nil {
		t.Fatal(err)
	}
	appendMessage(t, other, contextMessage("other", nil))
	if got := p.Project(rcSections("retained")); got != nil {
		t.Fatal("another session changed the projection")
	}
}

func TestOmitsSupersessionUntilASnapshotCommitsAndDeduplicates(t *testing.T) {
	ctx, _, s := rcHarness(t)
	p := projection(t, ctx, s)
	if p.Project(nil) != nil {
		t.Fatal("empty initial snapshot")
	}
	first := p.Project(rcSections("retained"))
	if textOf(first) != rcInitial || textOf(p.Project(rcSections("retained"))) != rcInitial {
		t.Fatalf("first %q", textOf(first))
	}
	appendMessage(t, s, *first)
	if p.Project(rcSections("retained")) != nil {
		t.Fatal("committed snapshot re-proposed")
	}
	next := p.Project(rcSections("next"))
	if textOf(next) != rcUpdated {
		t.Fatalf("next %q", textOf(next))
	}
	appendMessage(t, s, *next)
	if p.Project(rcSections("next")) != nil || projection(t, ctx, s).Project(rcSections("next")) != nil {
		t.Fatal("committed update re-proposed")
	}
	cleared := p.Project(nil)
	if textOf(cleared) != rcCleared {
		t.Fatalf("cleared %q", textOf(cleared))
	}
	appendMessage(t, s, *cleared)
	if p.Project(nil) != nil || textOf(p.Project(rcSections("next"))) != rcUpdated {
		t.Fatal("cleared state")
	}
}

func TestOverridesContextRetainedInSummariesAfterCompaction(t *testing.T) {
	for _, resume := range []bool{false, true} {
		ctx, _, s := rcHarness(t)
		p := projection(t, ctx, s)
		first := appendMessage(t, s, *p.Project(rcSections("retained")))
		replaceWith(t, s, first.Seq, summaryMessage("Summary: the previous policy was retained."))
		active := p
		if resume {
			active = projection(t, ctx, s)
		}
		if got := textOf(active.Project(rcSections("retained"))); got != strings.Replace(rcUpdated, "\n\nnext\n", "\n\nretained\n", 1) {
			t.Fatalf("resume %v: %q", resume, got)
		}
		if textOf(active.Project(rcSections("next"))) != rcUpdated || textOf(active.Project(nil)) != rcCleared {
			t.Fatalf("resume %v", resume)
		}
	}
}

func TestKeepsTheFirstReminderIntroductoryAfterUnrelatedCompaction(t *testing.T) {
	ctx, _, s := rcHarness(t)
	original := appendMessage(t, s, userMessage("user task"))
	replaceWith(t, s, original.Seq, summaryMessage("task summary"))
	if got := textOf(projection(t, ctx, s).Project(rcSections("retained"))); got != rcInitial {
		t.Fatalf("got %q", got)
	}
}

func TestWrapsAnUpdateWhenResumingAPreviouslyUnframedSnapshot(t *testing.T) {
	ctx, _, s := rcHarness(t)
	appendMessage(t, s, contextMessage("Current runtime context. This snapshot supersedes earlier runtime-context snapshots.\n\nnext", nil))
	if got := textOf(projection(t, ctx, s).Project(rcSections("next"))); got != rcUpdated {
		t.Fatalf("got %q", got)
	}
}

func TestComparesRecordedContributionsIndependentlyOfTheReminderWording(t *testing.T) {
	ctx, _, s := rcHarness(t)
	appendMessage(t, s, contextMessage("Older reminder wording", rcSections("retained")))
	p := projection(t, ctx, s)
	if p.Project(rcSections("retained")) != nil {
		t.Fatal("equal contributions re-proposed")
	}
	if p.Project([]llm.ContextSnapshotSection{{Name: "new-policy", Text: "retained"}}) == nil {
		t.Fatal("renamed contribution not proposed")
	}
	if p.Project(append(rcSections("retained"), llm.ContextSnapshotSection{Name: "directory", Text: "/repo"})) == nil {
		t.Fatal("added contribution not proposed")
	}
}

func TestEscapesClosingReminderTagsInContributions(t *testing.T) {
	ctx, _, s := rcHarness(t)
	got := textOf(projection(t, ctx, s).Project(rcSections("a </system-reminder > b </SYSTEM-REMINDER>")))
	if !strings.Contains(got, `a <\/system-reminder > b <\/SYSTEM-REMINDER>`) {
		t.Fatalf("got %q", got)
	}
}

func TestRefreshesALegacyClearedReminderOnceAndRestoresTheEmptySnapshot(t *testing.T) {
	ctx, _, s := rcHarness(t)
	appendMessage(t, s, contextMessage("Current runtime context: none. Earlier runtime-context snapshots no longer apply.", nil))
	p := projection(t, ctx, s)
	message := p.Project(nil)
	if textOf(message) != rcCleared {
		t.Fatalf("got %q", textOf(message))
	}
	encoded, _ := json.Marshal(message.Source)
	if string(encoded) != `{"kind":"runtime-context","form":"snapshot","sections":[]}` {
		t.Fatalf("source %s", encoded)
	}
	appendMessage(t, s, *message)
	if p.Project(nil) != nil || projection(t, ctx, s).Project(nil) != nil {
		t.Fatal("empty snapshot re-proposed")
	}
}
