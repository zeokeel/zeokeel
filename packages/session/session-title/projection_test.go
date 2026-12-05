// Port of DSH packages/session/session-title/tests/projection.spec.ts.

package sessiontitle

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

var projectionConfig = configOf(8, 64, 256)

func appendTitle(t *testing.T, s *session.Session, title string) session.SessionSeq {
	t.Helper()
	var messageSeq *session.SessionSeq
	for _, event := range s.Events() {
		if sessionTitleUserMessageOf(event) != nil {
			seq := event.Seq
			messageSeq = &seq
			break
		}
	}
	if messageSeq == nil {
		seq := appendHumanPrompt(s, "Title source").Seq
		messageSeq = &seq
	}
	return must(s.Append(EventSessionTitle, SessionTitleEventData{Title: title, MessageSeqs: []session.SessionSeq{*messageSeq}, Source: SessionTitleSource{Kind: SourceFallback}}, nil)).Seq
}

func titleValue(t *testing.T, w *world, s *session.Session) (any, bool) {
	t.Helper()
	snapshot := must(w.projections.Snapshot(s, nil))
	value, ok := snapshot.Values["title"]
	return value, ok
}

func asTitle(value any) string {
	switch text := value.(type) {
	case *string:
		if text == nil {
			return "<nil>"
		}
		return *text
	case string:
		return text
	case nil:
		return "<nil>"
	}
	return fmt.Sprintf("%T", value)
}

func TestTitleServesNullBeforeTheFirstTitleEvent(t *testing.T) {
	w := mount(t, projectionConfig)
	s := w.create("titled")
	value, ok := titleValue(t, w, s)
	if !ok || asTitle(value) != "<nil>" {
		t.Fatalf("%v %v", value, ok)
	}
	row := must(w.projections.Checkpoint(s))["title"]
	if row.Ver != 1 || row.Seq != -1 || string(row.Val) != "null" {
		t.Fatalf("%+v", row)
	}
}

func TestTitleIsLastWinsAndNotifiesTheChangeFeed(t *testing.T) {
	w := mount(t, projectionConfig)
	s := w.create("titled")
	// Go-only: the deferred fallback runs on its own goroutine (DSH: a
	// microtask after the synchronous title append), so let it land first.
	appendHumanPrompt(s, "Title source")
	w.settle()
	type change struct {
		value string
		seq   session.SessionSeq
	}
	changes := []change{}
	must(w.projections.OnChanged(w.ctx, func(_ *session.Session, key sp.ProjectionKey, value any, seq session.SessionSeq) {
		if key == "title" {
			changes = append(changes, change{asTitle(value), seq})
		}
	}))
	firstSeq := appendTitle(t, s, "First title")
	secondSeq := appendTitle(t, s, "Second title")
	turnStart(s, 1)
	if len(changes) != 2 || changes[0] != (change{"First title", firstSeq}) || changes[1] != (change{"Second title", secondSeq}) {
		t.Fatalf("%+v", changes)
	}
	snapshot := must(w.projections.Snapshot(s, nil))
	if asTitle(snapshot.Values["title"]) != "Second title" || snapshot.AsOfSeq != int(s.Seq())-1 {
		t.Fatalf("%+v", snapshot)
	}
}

func TestTitleReadsTheVersionOneStringCheckpoint(t *testing.T) {
	w := mount(t, projectionConfig)
	values := must(w.projections.ViewCheckpoint(sp.ProjectionCheckpoint{"title": {Ver: 1, Seq: 8, Val: json.RawMessage(`"Cached title"`)}}, nil))
	if asTitle(values["title"]) != "Cached title" {
		t.Fatalf("%+v", values)
	}
}

func TestLateMountFoldsTitlesAlreadyInTheLog(t *testing.T) {
	w := mount(t, nil)
	s := w.create("titled")
	appendTitle(t, s, "Pre-mount title")
	w.mountTitle(t, projectionConfig)
	if value, _ := titleValue(t, w, s); asTitle(value) != "Pre-mount title" {
		t.Fatalf("%v", value)
	}
}

func TestTitleKeyFollowsTheServiceLifetime(t *testing.T) {
	w := mount(t, nil)
	s := w.create("titled")
	if _, ok := titleValue(t, w, s); ok {
		t.Fatal("title key without the service")
	}
	w.mountTitle(t, projectionConfig)
	appendTitle(t, s, "Ephemeral")
	if value, _ := titleValue(t, w, s); asTitle(value) != "Ephemeral" {
		t.Fatalf("%v", value)
	}
	if err := w.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := titleValue(t, w, s); ok {
		t.Fatal("title key survived unload")
	}
}

func TestTitleInputIsABoundedCheckpointedAggregate(t *testing.T) {
	w := mount(t, nil)
	s := w.create("titled")
	turnStart(s, 1)
	for index := range 5000 {
		appendHumanPrompt(s, fmt.Sprintf("message %d", index))
	}
	w.mountTitle(t, projectionConfig)
	row := must(w.projections.Checkpoint(s))["titleInput"]
	var state TitleInputState
	if err := json.Unmarshal(row.Val, &state); err != nil {
		t.Fatal(err)
	}
	if state.Count != 5000 || state.First.Text != "message 0" || int(*state.LastSeq) != int(s.Seq())-1 {
		t.Fatalf("%+v", state)
	}
}

func TestRejectsInconsistentTitleInputCheckpoints(t *testing.T) {
	w := mount(t, projectionConfig)
	s := w.create("titled")
	checkpoint := must(w.projections.Checkpoint(s))
	row := checkpoint["titleInput"]
	restore := func(val string) error {
		malformed := sp.ProjectionCheckpoint{}
		for key, value := range checkpoint {
			malformed[key] = value
		}
		malformed["titleInput"] = sp.ProjectionCheckpointRow{Ver: row.Ver, Seq: row.Seq, Val: json.RawMessage(val)}
		_, err := w.projections.Restore(malformed, nil, 0, s.Header(), s.InheritedEventCount())
		return err
	}
	for _, state := range []string{
		`{"first":null,"count":1,"lastSeq":null}`,
		`{"first":{"seq":1,"text":"first"},"count":1,"lastSeq":null}`,
		`{"first":{"seq":1,"text":"first"},"count":0,"lastSeq":1}`,
		`{"first":{"seq":2,"text":"first"},"count":1,"lastSeq":1}`,
	} {
		if err := restore(state); err == nil || !strings.Contains(err.Error(), "title input state must pair its count with first and last message seqs") {
			t.Fatalf("%s: %v", state, err)
		}
	}
	if err := restore(`{"first":{"seq":1,"text":"first"},"count":1,"lastSeq":1}`); err != nil {
		t.Fatal(err)
	}
}
