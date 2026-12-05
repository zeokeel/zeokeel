// Port of DSH packages/session/session-persistence/tests/storage-contract.spec.ts.

package sessionpersistence_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

var location = &sp.SessionLocation{Kind: "jsonl", Path: "/store/session.jsonl"}

func TestAssertStoredID(t *testing.T) {
	m := persistencetest.Meta("bound", "")
	if err := sp.AssertStoredID(m.ID, m); err != nil {
		t.Fatal(err)
	}
	if err := sp.AssertStoredID("requested", m); err == nil || err.Error() != `stored session identity mismatch: requested "requested", header contains "bound"` {
		t.Fatal(err)
	}
}

func TestAssertVersionAndRefusalText(t *testing.T) {
	if err := sp.AssertVersion("current", session.SessionFormatVersion, nil); err != nil {
		t.Fatal(err)
	}
	err := sp.AssertVersion("newer", session.SessionFormatVersion+1, location)
	var refusal *sp.SessionFormatUnsupportedError
	if !errors.As(err, &refusal) || !strings.Contains(refusal.Message, "written by a newer harness — upgrade the harness to open it") ||
		!strings.HasSuffix(refusal.Message, "(raw log: /store/session.jsonl)") || refusal.Location.Path != location.Path {
		t.Fatalf("newer: %v", err)
	}
	err = sp.AssertVersion("older", session.SessionFormatVersion-1, nil)
	if !errors.As(err, &refusal) || refusal.Message != sp.SessionFormatVersionRefusal("older", session.SessionFormatVersion-1) || strings.Contains(refusal.Message, "raw log") {
		t.Fatalf("older: %v", err)
	}
	if got := sp.SessionFormatVersionRefusal("s", 5); got != `session "s" uses log format v5, but this harness reads only v4: the log was written by a newer harness — upgrade the harness to open it` {
		t.Fatal(got)
	}
	if got := sp.SessionFormatVersionRefusal("s", 3); got != `session "s" uses log format v3, older than the supported v4, and this build ships no upgrade path for it` {
		t.Fatal(got)
	}
}

func TestValidateStoredEvents(t *testing.T) {
	m := persistencetest.Meta("stored", "")
	events := persistencetest.OneTurnLog(t)
	if _, err := sp.ValidateStoredEvents(m, events, nil); err != nil {
		t.Fatal(err)
	}
	merged := persistencetest.Events(t, `{"type":"turn/end","seq":0,"time":1,"data":{"turn":1,"reason":{"kind":"merged-extension"}}}`)
	if _, err := sp.ValidateStoredEvents(m, merged, nil); err != nil {
		t.Fatalf("merge-extended reason: %v", err)
	}
	unknown := persistencetest.Events(t, `{"type":"mystery/event","seq":0,"time":1,"data":{}}`)
	_, err := sp.ValidateStoredEvents(m, unknown, location)
	want := `session "stored" contains event type "mystery/event" (seq 0) unknown to this harness and not marked ignorable; refusing to interpret the log — it was likely written by a newer harness (raw log: /store/session.jsonl)`
	if !sp.IsSessionFormatUnsupported(err) || err.Error() != want {
		t.Fatalf("unknown: %v", err)
	}
	ignorable := persistencetest.Events(t, `{"type":"mystery/event","seq":0,"time":1,"data":{},"ignorable":true}`)
	if _, err := sp.ValidateStoredEvents(m, ignorable, nil); err != nil {
		t.Fatal(err)
	}
	retired := persistencetest.Events(t, `{"type":"request/header","seq":0,"time":1,"data":{"reason":"fallback","header":{}}}`)
	retired[0].Data = mustValue(t, `{"reason":"fallback","header":{}}`)
	_, err = sp.ValidateStoredEvents(m, retired, nil)
	if !sp.IsSessionFormatUnsupported(err) || !strings.Contains(err.Error(), `with the unsupported legacy reason "fallback"`) {
		t.Fatalf("retired: %v", err)
	}
	damaged := persistencetest.Events(t, `{"type":"user/message","seq":0,"time":1,"data":{"id":"x","role":"user","content":[{"type":"text","text":"hi"}],"source":{"kind":"user"}},"surfaceOp":"append"}`)
	damaged[0].Data = mustValue(t, `{"role":"user","content":[{"type":"text","text":"hi"}],"source":{"kind":"user"}}`)
	_, err = sp.ValidateStoredEvents(persistencetest.Meta("damaged", ""), damaged, nil)
	var corruption *sp.SessionPersistenceCorruptionError
	if !errors.As(err, &corruption) || !strings.Contains(err.Error(), `stored session "damaged" failed validation`) || !strings.Contains(err.Error(), "lacks an identified message") || corruption.Cause == nil {
		t.Fatalf("damaged: %v", err)
	}
}

func TestMaterializeAppendBatchAndContiguity(t *testing.T) {
	original := persistencetest.OneTurnLog(t)
	batch, err := sp.MaterializeAppendBatch(original)
	if err != nil || !persistencetest.EqualEvents(batch, original) {
		t.Fatalf("batch: %v", err)
	}
	for _, bad := range []any{make(chan int), func() {}, map[string]any{"x": complex(1, 2)}} {
		_, err := sp.MaterializeAppendBatch([]session.SessionEvent{{Type: "turn/start", Data: bad}})
		if err == nil || !strings.Contains(err.Error(), "losslessly JSON-serializable") {
			t.Fatalf("%T accepted: %v", bad, err)
		}
	}
	second := persistencetest.SecondTurn(t)
	if err := sp.AssertContiguous("ok", second, 6); err != nil {
		t.Fatal(err)
	}
	if err := sp.AssertContiguous("ok", nil, 6); err != nil {
		t.Fatal(err)
	}
	if err := sp.AssertContiguous("stale", original, 6); err == nil || err.Error() != `append seq mismatch for "stale": expected 6 at index 0, got 0` {
		t.Fatal(err)
	}
	gapped := persistencetest.Events(t, `{"type":"turn/start","seq":6,"time":9,"data":{"turn":2}}`, `{"type":"turn/end","seq":8,"time":10,"data":{"turn":2,"reason":{"kind":"completed"}}}`)
	if err := sp.AssertContiguous("gapped", gapped, 6); err == nil || err.Error() != `append seq mismatch for "gapped": expected 7 at index 1, got 8` {
		t.Fatal(err)
	}
}

func TestErrorVocabulary(t *testing.T) {
	const id = session.SessionID("errored")
	cases := []struct {
		err  interface{ Name() string }
		name string
		msg  string
	}{
		{&sp.SessionPersistenceNotFoundError{SessionID: id}, "SessionPersistenceNotFoundError", `session "errored" not found`},
		{&sp.SessionAlreadyExistsError{SessionID: id}, "SessionAlreadyExistsError", `session "errored" already exists`},
		{&sp.SessionAlreadyOwnedError{SessionID: id}, "SessionAlreadyOwnedError", `session "errored" is already owned by an active write handle`},
		{&sp.SessionReadOnlyError{SessionID: id, Operation: "append"}, "SessionReadOnlyError", `session "errored": append is not available on a read handle`},
		{&sp.SessionOwnershipLostError{SessionID: id}, "SessionOwnershipLostError", `session "errored": write ownership was lost; close this handle and reopen`},
		{&sp.SessionHandleClosedError{SessionID: id, Operation: "read"}, "SessionHandleClosedError", `session "errored": read on a closed handle`},
	}
	for _, c := range cases {
		if c.err.Name() != c.name || fmt.Sprint(c.err) != c.msg {
			t.Errorf("%s: %q", c.name, fmt.Sprint(c.err))
		}
	}
}

func mustValue(t *testing.T, text string) any {
	t.Helper()
	events := persistencetest.Events(t, `{"type":"x/y","seq":0,"time":0,"data":`+text+`,"ignorable":true}`)
	return events[0].Data
}
