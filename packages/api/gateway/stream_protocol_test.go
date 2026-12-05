// Port of DSH packages/api/gateway/tests/stream-protocol.host.spec.ts and
// remote-event-protocol.host.spec.ts (Host-side parsers and projections;
// parseRemoteStreamServerMessage and projectRemoteEventRejection are
// Client-side and not ported).

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/typert/protocol"
)

func TestParseRemoteStreamClientMessageAcceptsEveryVariant(t *testing.T) {
	cases := []struct {
		text string
		want RemoteStreamClientMessage
	}{
		{`{"type":"open","streamId":"stream-1","endpoint":"feed/follow","payload":{"cursor":1}}`, RemoteStreamClientMessage{Type: "open", StreamID: "stream-1", Endpoint: "feed/follow", Payload: json.RawMessage(`{"cursor":1}`)}},
		{`{"type":"cancel","streamId":"stream-1"}`, RemoteStreamClientMessage{Type: "cancel", StreamID: "stream-1"}},
		{`{"type":"item","streamId":"stream-1","value":{"line":"ls\n"}}`, RemoteStreamClientMessage{Type: "item", StreamID: "stream-1", Value: json.RawMessage(`{"line":"ls\n"}`)}},
		{`{"type":"item","streamId":"stream-1"}`, RemoteStreamClientMessage{Type: "item", StreamID: "stream-1"}},
		{`{"type":"end","streamId":"stream-1"}`, RemoteStreamClientMessage{Type: "end", StreamID: "stream-1"}},
	}
	for _, c := range cases {
		got, err := ParseRemoteStreamClientMessage([]byte(c.text))
		if err != nil || got.Type != c.want.Type || got.StreamID != c.want.StreamID || got.Endpoint != c.want.Endpoint ||
			string(got.Payload) != string(c.want.Payload) || string(got.Value) != string(c.want.Value) {
			t.Errorf("%s: got %+v %v", c.text, got, err)
		}
	}
}

func TestParseRemoteStreamClientMessageRejectsInvalidMessages(t *testing.T) {
	for _, text := range []string{
		`{"type":"open","streamId":"","endpoint":"feed/follow","payload":{}}`,
		`{"type":"open","streamId":"stream-1","endpoint":"","payload":{}}`,
		`{"type":"open","streamId":"stream-1","endpoint":"feed/follow"}`,
		`{"type":"cancel","streamId":"stream-1","extra":true}`,
		`{"type":"item","streamId":"","value":"line"}`,
		`{"type":"item","streamId":"stream-1","value":"line","extra":true}`,
		`{"type":"item","streamId":"stream-1","endpoint":"feed/follow"}`,
		`{"type":"end","streamId":""}`,
		`{"type":"end","streamId":"stream-1","value":"line"}`,
		`{"type":"unknown","streamId":"stream-1"}`,
		// An uplink item whose value is not lossless JSON.
		`{"type":"item","streamId":"stream-1","value":-0}`,
		// The removed logical-stream input message.
		`{"type":"input","streamId":"stream-1","value":{"answer":true}}`,
	} {
		if _, err := ParseRemoteStreamClientMessage([]byte(text)); err == nil || err.Error() != "api gateway: invalid Remote stream client message" {
			t.Errorf("%s: got %v", text, err)
		}
	}
}

func TestParseRemoteEventResultAcceptsDelegationValuesAndRejections(t *testing.T) {
	cases := []struct {
		text string
		want RemoteEventResult
	}{
		{`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"next"}}`, RemoteEventResult{"client-1", "event-1", RemoteEventResultOutcome{Kind: "next"}}},
		{`{"clientId":"client-1","eventId":"event-2","outcome":{"kind":"result"}}`, RemoteEventResult{"client-1", "event-2", RemoteEventResultOutcome{Kind: "result"}}},
		{`{"clientId":"client-1","eventId":"event-3","outcome":{"kind":"result","value":{"accepted":true}}}`, RemoteEventResult{"client-1", "event-3", RemoteEventResultOutcome{Kind: "result", Value: json.RawMessage(`{"accepted":true}`), HasValue: true}}},
		{`{"clientId":"client-1","eventId":"event-minimal","outcome":{"kind":"rejected","error":{"name":"Error","message":"offline"}}}`, RemoteEventResult{"client-1", "event-minimal", RemoteEventResultOutcome{Kind: "rejected", Error: RemoteEventRejection{Name: "Error", Message: "offline"}}}},
		{`{"clientId":"client-1","eventId":"event-4","outcome":{"kind":"rejected","error":{"name":"ApprovalError","message":"declined","code":"DECLINED","details":{"retryable":false}}}}`, RemoteEventResult{"client-1", "event-4", RemoteEventResultOutcome{Kind: "rejected", Error: RemoteEventRejection{Name: "ApprovalError", Message: "declined", Code: "DECLINED", Details: json.RawMessage(`{"retryable":false}`)}}}},
	}
	for _, c := range cases {
		got, err := ParseRemoteEventResult(json.RawMessage(c.text))
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(c.want)
		if err != nil || string(gotJSON) != string(wantJSON) {
			t.Errorf("%s: got %s %v", c.text, gotJSON, err)
		}
	}
}

func TestParseRemoteEventResultRejectsInvalidFrames(t *testing.T) {
	for _, text := range []string{
		`null`,
		`[]`,
		`{}`,
		`{"clientId":"","eventId":"event-1","outcome":{"kind":"next"}}`,
		`{"clientId":"client-1","eventId":"","outcome":{"kind":"next"}}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":null}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"next"},"extra":true}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"next","value":null}}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"result","extra":true}}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"unknown"}}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"rejected","error":null}}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"rejected","error":{"name":"","message":"bad"}}}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"rejected","error":{"name":"Error","message":1}}}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"rejected","error":{"name":"Error","message":"bad","code":1}}}`,
		`{"clientId":"client-1","eventId":"event-1","outcome":{"kind":"rejected","error":{"name":"Error","message":"bad","extra":true}}}`,
	} {
		if _, err := ParseRemoteEventResult(json.RawMessage(text)); err == nil || !strings.HasPrefix(err.Error(), "api gateway: invalid Remote event") {
			t.Errorf("%s: got %v", text, err)
		}
	}
}

type agentSubject struct{ kind string }

func TestProjectRemoteEventRequestRemovesOnlyAgentAndSignal(t *testing.T) {
	agent := &agentSubject{"agent"}
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	nested := map[string]any{"agent": "nested", "signal": "payload"}
	projected, err := ProjectRemoteEventRequest(map[string]any{"agent": agent, "signal": signal, "prompt": "approve?", "nested": nested}, agent)
	if err != nil || projected.Signal != signal {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(projected.Request)
	if string(encoded) != `{"nested":{"agent":"nested","signal":"payload"},"prompt":"approve?"}` {
		t.Fatalf("got %s", encoded)
	}
	omitted, err := ProjectRemoteEventRequest(map[string]any{"agent": agent, "accepted": true}, agent)
	if err != nil || omitted.Signal != nil || len(omitted.Request) != 1 {
		t.Fatalf("got %+v %v", omitted, err)
	}
}

func TestProjectRemoteEventRequestRejections(t *testing.T) {
	agent := &agentSubject{"agent"}
	cases := []struct {
		request map[string]any
		want    string
	}{
		{nil, "must carry its scoped Agent directly"},
		{map[string]any{}, "must carry its scoped Agent directly"},
		{map[string]any{"agent": &agentSubject{}}, "must carry its scoped Agent directly"},
		{map[string]any{"agent": agent, "signal": "abort"}, "request signal must be an AbortSignal"},
		{map[string]any{"agent": agent, "value": math.NaN()}, "request is not lossless JSON data"},
		{map[string]any{"agent": agent, "value": func() {}}, "request is not lossless JSON data"},
	}
	for _, c := range cases {
		_, err := ProjectRemoteEventRequest(c.request, agent)
		var typeErr *TypeError
		if err == nil || !errors.As(err, &typeErr) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: got %v", c.request, err)
		}
	}
}

func TestRestoreRemoteEventRejectionPreservesStableFields(t *testing.T) {
	restored := RestoreRemoteEventRejection(RemoteEventRejection{Name: "ApprovalError", Message: "declined", Code: "DECLINED", Details: json.RawMessage(`{"retryable":false}`)})
	var rejection *RemoteEventRejectionError
	if !errors.As(restored, &rejection) || rejection.Name != "ApprovalError" || rejection.Message != "declined" || rejection.Code != "DECLINED" || string(rejection.Details) != `{"retryable":false}` {
		t.Fatalf("got %#v", restored)
	}
	plain := RestoreRemoteEventRejection(RemoteEventRejection{Name: "Error", Message: "offline"})
	if !errors.As(plain, &rejection) || rejection.Code != "" || rejection.Details != nil || plain.Error() != "offline" {
		t.Fatalf("got %#v", plain)
	}
}

func TestIsRemoteJSONValue(t *testing.T) {
	if !protocol.IsRemoteJSONRaw(json.RawMessage(`{"null":null,"string":"value","boolean":true,"number":1.5,"array":[{"value":1},{"value":1}]}`)) {
		t.Fatal("lossless value rejected")
	}
	for _, text := range []string{`-0`, `[-0.0]`, `1e999`, `{"a":`, ``} {
		if protocol.IsRemoteJSONRaw(json.RawMessage(text)) {
			t.Errorf("%q accepted", text)
		}
	}
	for _, value := range []any{math.NaN(), math.Inf(1), math.Copysign(0, -1), func() {}, make(chan int)} {
		if IsRemoteJSONGoValue(value) {
			t.Errorf("%v accepted", value)
		}
	}
	cycle := map[string]any{}
	cycle["self"] = cycle
	if IsRemoteJSONGoValue(cycle) {
		t.Error("cycle accepted")
	}
}
