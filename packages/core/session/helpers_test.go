// Go-only test helpers (DSH tests build events from object literals).

package session

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// ev decodes one event envelope literal.
func ev(t testing.TB, js string) SessionEvent {
	t.Helper()
	value, err := sf.ParseJSON([]byte(js))
	if err != nil {
		t.Fatalf("parse %s: %v", js, err)
	}
	event, err := EventFromValue(value)
	if err != nil {
		t.Fatalf("decode %s: %v", js, err)
	}
	return event
}

// evs decodes several envelope literals.
func evs(t testing.TB, js ...string) []SessionEvent {
	t.Helper()
	out := make([]SessionEvent, len(js))
	for i, s := range js {
		out[i] = ev(t, s)
	}
	return out
}

// jv parses a JSON value literal.
func jv(t testing.TB, js string) sf.Value {
	t.Helper()
	value, err := sf.ParseJSON([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func mustErr(t testing.TB, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("expected error containing %q, got %q", want, err.Error())
	}
}

func mustOK(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func types(events []SessionEvent) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Type
	}
	return out
}

func eqStrings(t testing.TB, got, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func offset(n int) *SessionLogOffset {
	o := SessionLogOffset(n)
	return &o
}

func seqPtr(n int) *SessionSeq {
	s := SessionSeq(n)
	return &s
}

// newStore returns a root context with the sessions service.
func newStore(t testing.TB) (cordis.Context, *SessionStore) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	store, ok := root.Get(Key)
	if !ok {
		t.Fatal("sessions service missing")
	}
	return root, store
}

const (
	userMsg      = `{"role":"user","id":"u1","content":[{"type":"text","text":"hello"}],"source":{"kind":"user"}}`
	assistantMsg = `{"role":"assistant","id":"a1","content":[{"type":"text","text":"hi"}],"source":{"kind":"model","provider":"mock","model":"mock"}}`
)

func userEvent(seq int) string {
	return `{"type":"user/message","seq":` + itoa(seq) + `,"time":0,"data":` + userMsgID("u"+itoa(seq)) + `,"surfaceOp":"append"}`
}

func userMsgID(id string) string {
	return `{"role":"user","id":"` + id + `","content":[{"type":"text","text":"hello"}],"source":{"kind":"user"}}`
}

func itoa(n int) string {
	return strings.TrimSpace(sf.Stringify(float64(n)))
}

func turnStart(seq int) string {
	return `{"type":"turn/start","seq":` + itoa(seq) + `,"time":0,"data":{"turn":1}}`
}

func inheritedMarker(seq int) string {
	return `{"type":"session/end-seed","seq":` + itoa(seq) + `,"time":0,"data":{"inherited":true}}`
}
