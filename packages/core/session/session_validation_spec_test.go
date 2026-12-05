// Port of the remaining validation cases of DSH
// packages/core/session/tests/session.spec.ts: the pre-provider/shape checks a
// seed and a restored log must pass before the log is adopted.

package session

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// restoredHeader is the minimal current-version header the restore cases use.
func restoredHeader(id SessionID) SessionHeader {
	return SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: 1, DelegationDepth: depthPtr(0)}
}

func depthPtr(n int) *int { return &n }

func TestSessionSpecRejectsPreProviderHeadersAndAssistantMessagesOnSeed(t *testing.T) {
	// A request/header from before the provider/model pair was required.
	mustErr(t, seedError(t, "old-header",
		`{"type":"request/header","seq":0,"time":1,"data":{"header":{"config":{"model":"old-model"}},"reason":"initial"}}`),
		"seed request/header at index 0 lacks provider/model")
	// An assistant/message without an identified message.
	mustErr(t, seedError(t, "old-assistant",
		`{"type":"assistant/message","seq":0,"time":1,"data":{"turn":1,"step":1,"content":[{"type":"text","text":"old"}]},"surfaceOp":"append"}`),
		"seed assistant/message at index 0 lacks an identified message")
	// A header record that is not an object at all.
	mustErr(t, seedError(t, "malformed-header",
		`{"type":"request/header","seq":0,"time":1,"data":{"header":"old-header"}}`),
		"seed request/header at index 0 header must be an object")
	// Unrelated primitive data on a plugin event is preserved verbatim.
	literal := `{"type":"plugin/event","seq":0,"time":1,"data":null}`
	s, err := NewSession("primitive-plugin-data", evs(t, literal), nil, nil, nil)
	mustOK(t, err)
	if got := s.Events()[0].Data; got != nil {
		t.Fatalf("plugin event data = %#v", got)
	}
	if got := sf.Stringify(s.Events()[0].Data); got != "null" {
		t.Fatalf("plugin event data = %s", got)
	}
}

func TestSessionSpecValidatesAssistantSettlementFieldsWithoutReplayingStreams(t *testing.T) {
	id := SessionID("invalid-restored-assistant-stream")
	for _, data := range []string{
		`null`,
		`{"turn":"1","step":1,"stream":[]}`,
		`{"turn":-1,"step":1,"stream":[]}`,
		`{"turn":1.5,"step":1,"stream":[]}`,
		`{"turn":1,"step":"1","stream":[]}`,
		`{"turn":1,"step":-1,"stream":[]}`,
		`{"turn":1,"step":1.5,"stream":[]}`,
		`{"turn":1,"step":1,"stream":null}`,
	} {
		_, err := RestoreSession(id, evs(t,
			`{"type":"assistant/attempt","seq":0,"time":1,"data":`+data+`}`), restoredHeader(id), 0, SeedDetached, nil)
		mustErr(t, err, "invalid settlement fields")
	}
	// -0 is a distinct durable value from 0 in JS; Go's number domain keeps the
	// bit pattern and the same rejection.
	for _, data := range []string{
		`{"turn":-0,"step":1,"stream":[]}`,
		`{"turn":1,"step":-0,"stream":[]}`,
	} {
		_, err := RestoreSession(id, evs(t,
			`{"type":"assistant/attempt","seq":0,"time":1,"data":`+data+`}`), restoredHeader(id), 0, SeedDetached, nil)
		mustErr(t, err, "invalid settlement fields")
	}
	// A settlement whose embedded stream does not match its message is
	// accepted as-is: the stream is never replayed during validation.
	mismatched := ev(t, `{"type":"assistant/message","seq":0,"time":1,"data":{"turn":1,"step":1,"message":{"id":"message","role":"assistant","content":[{"type":"text","text":"different"}],"source":{"kind":"model","provider":"mock","model":"mock"}},"stream":[{"type":"text-chunks","time0":1,"index":0,"dt":[],"texts":["streamed"]}]},"surfaceOp":"append"}`)
	restored, err := RestoreSession(id, []SessionEvent{mismatched}, restoredHeader(id), 0, SeedDetached, nil)
	mustOK(t, err)
	if got, ok := restored.EventAt(0); !ok || sf.Stringify(got.Data) != sf.Stringify(mismatched.Data) {
		t.Fatalf("restored event = %#v", got)
	}
}

func TestSessionSpecRejectsHistoricalOrMalformedRequestHeaderLifecycleMarkers(t *testing.T) {
	header := func(reason, startsSeries string) string {
		data := `"reason":` + reason
		if startsSeries != "" {
			data += `,"startsSeries":` + startsSeries
		}
		return `{"type":"request/header","seq":0,"time":1,"data":{"header":{"config":{"provider":"mock","model":"model"}},` + data + `}}`
	}
	for _, reason := range []string{`"fallback"`, `"unknown"`, `null`} {
		mustErr(t, seedError(t, "invalid-header-reason", header(reason, "")),
			"seed request/header at index 0 has an invalid reason")
	}
	for _, startsSeries := range []string{`false`, `1`, `"true"`} {
		mustErr(t, seedError(t, "invalid-series-marker", header(`"initial"`, startsSeries)),
			"seed request/header at index 0 has an invalid startsSeries marker")
	}
	// The current markers are accepted.
	if _, err := NewSession("valid-header", evs(t, header(`"initial"`, `true`)), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSessionSpecRejectsEventSpecificMalformedMessageShapes(t *testing.T) {
	const (
		user      = `{"id":"user","role":"user","content":[{"type":"text","text":"content"}],"source":{"kind":"user"}}`
		assistant = `{"id":"assistant","role":"assistant","content":[{"type":"text","text":"content"}],"source":{"kind":"model","provider":"mock","model":"mock"}}`
		tool      = `{"id":"tool","role":"tool","toolCallId":"call","content":[{"type":"text","text":"result"}],"source":{"kind":"tool","callId":"call"}}`
	)
	cases := []struct{ name, event, want string }{
		{
			"message record",
			`{"type":"user/message","seq":0,"time":1,"surfaceOp":"append","data":null}`,
			"lacks an identified message",
		},
		{
			"user role",
			`{"type":"user/message","seq":0,"time":1,"surfaceOp":"append","data":{"id":"user","role":"assistant","content":[{"type":"text","text":"content"}],"source":{"kind":"user"}}}`,
			`message must have role "user"`,
		},
		{
			"source",
			`{"type":"user/message","seq":0,"time":1,"surfaceOp":"append","data":{"id":"user","role":"user","content":[{"type":"text","text":"content"}],"source":null}}`,
			"message has invalid source",
		},
		{
			"content shape",
			`{"type":"user/message","seq":0,"time":1,"surfaceOp":"append","data":{"id":"user","role":"user","content":"not-an-array","source":{"kind":"user"}}}`,
			"message has invalid content",
		},
		{
			"assistant source",
			`{"type":"assistant/message","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":` +
				`{"id":"assistant","role":"assistant","content":[{"type":"text","text":"content"}],"source":{"kind":"user"}}}}`,
			"message must have model source",
		},
		{
			"tool source",
			`{"type":"tool/result","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":` +
				`{"id":"tool","role":"tool","toolCallId":"call","content":[{"type":"text","text":"result"}],"source":{"kind":"user"}}}}`,
			"message must have tool source",
		},
		{
			"system role",
			`{"type":"system/message","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":` +
				`{"id":"system","role":"user","content":[{"type":"text","text":"content"}],"source":{"kind":"system-prompt"}}}}`,
			`message must have role "system"`,
		},
		{
			"system source",
			`{"type":"system/message","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":` +
				`{"id":"system","role":"system","content":[{"type":"text","text":"content"}],"source":{"kind":"runtime-context"}}}}`,
			"message must have system-prompt source",
		},
		{
			"tool role",
			`{"type":"tool/result","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":` +
				`{"id":"tool","role":"user","toolCallId":"call","content":[{"type":"text","text":"result"}],"source":{"kind":"tool","callId":"call"}}}}`,
			`message must have role "tool"`,
		},
		{
			"tool correlation",
			`{"type":"tool/result","seq":0,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":` +
				`{"id":"tool","role":"tool","toolCallId":"call","content":[{"type":"text","text":"result"}],"source":{"kind":"tool","callId":"other-call"}}}}`,
			"message has mismatched tool call ids",
		},
	}
	_ = user
	_ = assistant
	_ = tool
	for _, tc := range cases {
		mustErr(t, seedError(t, SessionID("invalid-"+tc.name), tc.event), tc.want)
	}
}

// seedError creates a detached session from seed event literals and returns
// the construction error.
func seedError(t *testing.T, id SessionID, literals ...string) error {
	t.Helper()
	_, err := NewSession(id, evs(t, literals...), nil, nil, nil)
	return err
}
