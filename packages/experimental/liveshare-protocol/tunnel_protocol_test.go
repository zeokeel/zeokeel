// Port of DSH packages/experimental/liveshare-protocol/tests/protocol-frames.spec.ts,
// tests/ipc-token.spec.ts, tests/share-access-state.spec.ts and
// tests/protocol-utilities.spec.ts.
//
// The recorded frames are DSH's own fixtures (tests/frames/**, copied verbatim
// into testdata/): each one is read through the codec its direction names and
// compared field for field with the recording.

package liveshareprotocol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

type recordedFrame struct {
	Dir      string         `json:"dir"`
	Note     string         `json:"note"`
	Frame    map[string]any `json:"frame"`
	Text     *string        `json:"text"`
	Optional []string       `json:"optional"`
	Refusal  *refusalRecord `json:"refusal"`
}

type refusalRecord struct {
	Status int `json:"status"`
	Body   struct {
		Error string `json:"error"`
	} `json:"body"`
}

const registrationToken = "11111111-1111-4111-8111-111111111111"

func readRecorded(t *testing.T, directory string) []recordedFrame {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join("testdata", "frames", directory))
	if err != nil {
		t.Fatalf("read frames: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	frames := make([]recordedFrame, 0, len(names))
	for _, name := range names {
		content, err := os.ReadFile(filepath.Join("testdata", "frames", directory, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		var frame recordedFrame
		if err := json.Unmarshal(content, &frame); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		frames = append(frames, frame)
	}
	return frames
}

// wireText is the socket text a recording stands for.
func wireText(recorded recordedFrame) string {
	if recorded.Text != nil {
		return *recorded.Text
	}
	encoded, _ := json.Marshal(recorded.Frame)
	return string(encoded)
}

// parseRecorded reads one recorded frame through the codec its direction names.
func parseRecorded(direction, text string) (any, bool) {
	switch direction {
	case "relay->gateway":
		frame, ok := ParseRelayFrame(text)
		return frame, ok
	case "gateway->relay":
		frame, ok := ParseGatewayFrame(text)
		return frame, ok
	case "host->worker":
		var value any
		if err := json.Unmarshal([]byte(text), &value); err != nil {
			return nil, false
		}
		command, ok := ParseTunnelWorkerCommand(value)
		return command, ok
	case "worker->host":
		var value any
		if err := json.Unmarshal([]byte(text), &value); err != nil {
			return nil, false
		}
		event, ok := ParseTunnelWorkerEvent(value)
		return event, ok
	}
	return nil, false
}

// asPlainValue re-encodes one parsed frame into the JSON value a recording
// holds, so the comparison is over members and values (a recording's member
// order is data, not the frame's order).
func asPlainValue(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal parsed frame: %v", err)
	}
	var plain any
	if err := json.Unmarshal(encoded, &plain); err != nil {
		t.Fatalf("unmarshal parsed frame: %v", err)
	}
	return plain
}

func withoutField(frame map[string]any, field string) map[string]any {
	out := make(map[string]any, len(frame))
	for key, value := range frame {
		if key == field {
			continue
		}
		out[key] = value
	}
	return out
}

func TestRecordedFramesRoundTrip(t *testing.T) {
	for _, recorded := range readRecorded(t, "v1") {
		parsed, ok := parseRecorded(recorded.Dir, wireText(recorded))
		if !ok {
			t.Fatalf("%s: frame refused", recorded.Note)
		}
		if got := asPlainValue(t, parsed); !reflect.DeepEqual(got, recorded.Frame) {
			t.Fatalf("%s: parsed %v, want %v", recorded.Note, got, recorded.Frame)
		}
	}
}

func TestRecordedFramesKeepOptionalFieldsOptional(t *testing.T) {
	for _, recorded := range readRecorded(t, "v1") {
		if _, ok := parseRecorded(recorded.Dir, wireText(recorded)); !ok {
			continue
		}
		for _, field := range recorded.Optional {
			without := recorded
			without.Frame = withoutField(recorded.Frame, field)
			parsed, ok := parseRecorded(recorded.Dir, wireText(without))
			if !ok {
				t.Fatalf("%s (without %s): frame refused", recorded.Note, field)
			}
			if got := asPlainValue(t, parsed); !reflect.DeepEqual(got, without.Frame) {
				t.Fatalf("%s (without %s): parsed %v, want %v", recorded.Note, field, got, without.Frame)
			}
		}
	}
}

func TestRecordedFramesRefuseUnknownFrames(t *testing.T) {
	for _, recorded := range readRecorded(t, "unknown") {
		if _, ok := parseRecorded(recorded.Dir, wireText(recorded)); ok {
			t.Fatalf("%s: frame accepted", recorded.Note)
		}
	}
}

func TestRequestIdentityFieldsStayRequired(t *testing.T) {
	for _, recorded := range readRecorded(t, "v1") {
		if recorded.Dir != "relay->gateway" || recorded.Frame["type"] != "share-rpc" {
			continue
		}
		for _, field := range []string{"id", "actor"} {
			without := recorded
			without.Frame = withoutField(recorded.Frame, field)
			if _, ok := parseRecorded(recorded.Dir, wireText(without)); ok {
				t.Fatalf("share-rpc without %s accepted", field)
			}
		}
	}
}

func TestUnsupportedFrameRefusalAnswersFramesItCannotServe(t *testing.T) {
	for _, recorded := range readRecorded(t, "unknown") {
		if recorded.Dir != "relay->gateway" {
			continue
		}
		refusal, ok := UnsupportedFrameRefusal(wireText(recorded))
		if recorded.Refusal == nil {
			if ok {
				t.Fatalf("%s: refused with %+v", recorded.Note, refusal)
			}
			continue
		}
		if !ok {
			t.Fatalf("%s: no refusal", recorded.Note)
		}
		if refusal.Status != recorded.Refusal.Status || refusal.Body.(map[string]any)["error"] != recorded.Refusal.Body.Error {
			t.Fatalf("%s: refusal %+v", recorded.Note, refusal)
		}
	}
}

func TestUnsupportedFrameRefusalAnswersNothingForServedFrames(t *testing.T) {
	for _, recorded := range readRecorded(t, "v1") {
		if recorded.Dir != "relay->gateway" {
			continue
		}
		if refusal, ok := UnsupportedFrameRefusal(wireText(recorded)); ok {
			t.Fatalf("%s: refused with %+v", recorded.Note, refusal)
		}
	}
}

func TestRejectedCommandShareID(t *testing.T) {
	cases := []struct {
		value any
		want  string
		ok    bool
	}{
		{map[string]any{"type": "set-share-mode", "shareId": "share-one"}, "share-one", true},
		{map[string]any{"type": "add-share", "share": map[string]any{"shareId": "share-two"}}, "share-two", true},
		{map[string]any{"type": "set-share-mode"}, "", false},
		{map[string]any{"type": "remove-share", "shareId": ""}, "", false},
		{map[string]any{"type": "add-share", "share": map[string]any{"sessionId": "session-one"}}, "", false},
		{map[string]any{"share": map[string]any{"shareId": ""}}, "", false},
		{map[string]any{"share": "not-an-object"}, "", false},
		{map[string]any{}, "", false},
		{nil, "", false},
		{"share-one", "", false},
	}
	for _, testCase := range cases {
		got, ok := RejectedCommandShareID(testCase.value)
		if ok != testCase.ok || got != testCase.want {
			t.Fatalf("RejectedCommandShareID(%v) = %q %v, want %q %v", testCase.value, got, ok, testCase.want, testCase.ok)
		}
	}
}

func TestMalformedTextIsRefusedWithoutPanicking(t *testing.T) {
	malformed := []string{"", "{", "null", "[]", `"share-rpc"`, `{"type":"share-rpc"}`, `{"id":1}`, `{"type":"share-rpc","id":"7"}`}
	for _, text := range malformed {
		if _, ok := ParseRelayFrame(text); ok {
			t.Fatalf("ParseRelayFrame(%q) accepted", text)
		}
		if _, ok := ParseGatewayFrame(text); ok {
			t.Fatalf("ParseGatewayFrame(%q) accepted", text)
		}
	}
}

func TestProtocolVersion(t *testing.T) {
	if ProtocolVersion != 1 {
		t.Fatalf("ProtocolVersion = %d", ProtocolVersion)
	}
}

func TestAdditiveWireFieldsRejectInvalidValues(t *testing.T) {
	actor := map[string]any{"providerId": "example", "tenantId": "tenant-a", "subjectId": "user-one"}
	request := func(overrides map[string]any) (any, bool) {
		merge := map[string]any{}
		for key, value := range actor {
			merge[key] = value
		}
		for key, value := range overrides {
			merge[key] = value
		}
		text, _ := json.Marshal(map[string]any{"type": "share-rpc", "id": 1, "body": map[string]any{}, "actor": merge})
		if frame, ok := ParseGatewayFrame(string(text)); ok {
			return frame, ok
		}
		return ParseRelayFrame(string(text))
	}
	if _, ok := request(nil); !ok {
		t.Fatal("absent credential refused")
	}
	if _, ok := request(map[string]any{"credential": 123}); ok {
		t.Fatal("non-string credential accepted")
	}
	if _, ok := request(map[string]any{"displayName": "许翰翔"}); !ok {
		t.Fatal("display name refused")
	}
	if _, ok := request(map[string]any{"displayName": ""}); ok {
		t.Fatal("blank display name accepted")
	}
	if _, ok := request(map[string]any{"displayName": 7}); ok {
		t.Fatal("non-string display name accepted")
	}

	share := map[string]any{
		"shareId": "share", "sessionId": "session", "sessionTitle": "Source", "accessMode": "selected",
		"relay": "wss://relay.test", "gatewayToken": "token", "ownerDisplayName": "Owner", "allowedSubjectIds": []any{},
	}
	bogus := map[string]any{}
	for key, value := range share {
		bogus[key] = value
	}
	bogus["connection"] = map[string]any{"mode": "bogus"}
	if _, ok := ParseTunnelWorkerCommand(map[string]any{"type": "add-share", "registrationToken": "12345678-1234-4123-8123-123456789abc", "share": bogus}); ok {
		t.Fatal("unknown connection mode accepted")
	}
	command, ok := ParseTunnelWorkerCommand(map[string]any{"type": "add-share", "registrationToken": "12345678-1234-4123-8123-123456789abc", "share": share})
	if !ok || command.Share.Connection == nil || command.Share.Connection.Mode != ConnectionRelay {
		t.Fatalf("absent connection did not default to relay: %+v", command.Share)
	}
}

func TestHostWorkerRequestTokens(t *testing.T) {
	identity := map[string]any{"registrationToken": registrationToken, "token": "worker-unique-request", "shareId": "share", "id": 1}
	frames := []map[string]any{
		{"type": "share-rpc-response", "status": 200, "body": map[string]any{"answer": true}},
		{"type": "share-rpc-request", "body": map[string]any{"op": "stream-read"},
			"actor": map[string]any{"providerId": "mock", "tenantId": "mock", "subjectId": "alice"}},
		{"type": "share-rpc-cancel"},
	}
	parse := func(frame map[string]any) bool {
		if frame["type"] == "share-rpc-response" {
			_, ok := ParseTunnelWorkerCommand(frame)
			return ok
		}
		_, ok := ParseTunnelWorkerEvent(frame)
		return ok
	}
	for _, frame := range frames {
		complete := map[string]any{}
		for key, value := range identity {
			complete[key] = value
		}
		for key, value := range frame {
			complete[key] = value
		}
		if !parse(complete) {
			t.Fatalf("%v refused with complete identity", frame["type"])
		}
		for _, field := range []string{"registrationToken", "token", "id", "shareId"} {
			if parse(withoutField(complete, field)) {
				t.Fatalf("%v accepted without %s", frame["type"], field)
			}
		}
		for _, token := range []any{"", nil, 1} {
			withToken := map[string]any{}
			for key, value := range complete {
				withToken[key] = value
			}
			withToken["token"] = token
			if parse(withToken) {
				t.Fatalf("%v accepted token %v", frame["type"], token)
			}
		}
		for _, id := range []any{0, -1, 1.5, "1"} {
			withID := map[string]any{}
			for key, value := range complete {
				withID[key] = value
			}
			withID["id"] = id
			if parse(withID) {
				t.Fatalf("%v accepted id %v", frame["type"], id)
			}
		}
		blank := map[string]any{}
		for key, value := range complete {
			blank[key] = value
		}
		blank["shareId"] = ""
		if parse(blank) {
			t.Fatalf("%v accepted an empty share id", frame["type"])
		}
	}
	response := map[string]any{"type": "share-rpc-response", "registrationToken": registrationToken,
		"token": "worker-unique-request", "shareId": "share", "id": 1}
	for _, status := range []any{99, 600, 200.5} {
		withStatus := map[string]any{}
		for key, value := range response {
			withStatus[key] = value
		}
		withStatus["status"] = status
		if _, ok := ParseTunnelWorkerCommand(withStatus); ok {
			t.Fatalf("status %v accepted", status)
		}
	}
	if _, ok := ParseTunnelWorkerEvent(map[string]any{"type": "share-rpc-request", "registrationToken": registrationToken,
		"token": "worker-unique-request", "id": 1, "shareId": "share", "body": map[string]any{}}); ok {
		t.Fatal("request without actor accepted")
	}
}

func shareSpecFixture() map[string]any {
	return map[string]any{
		"shareId": "share-one", "sessionId": "session-one", "sessionTitle": "Title", "accessMode": "selected",
		"relay": "wss://relay.example", "gatewayToken": "token-one", "ownerDisplayName": "Owner",
		"allowedSubjectIds": []any{"viewer"},
	}
}

func withFields(base map[string]any, overrides map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(overrides))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range overrides {
		out[key] = value
	}
	return out
}

func TestTunnelWorkerCommandsAndShareSpecValidation(t *testing.T) {
	if command, ok := ParseTunnelWorkerCommand(map[string]any{"type": "shutdown"}); !ok || command.Type != "shutdown" {
		t.Fatal("shutdown refused")
	}
	if command, ok := ParseTunnelWorkerCommand(map[string]any{"type": "remove-share", "shareId": "share-one"}); !ok || command.ShareID != "share-one" {
		t.Fatal("remove-share refused")
	}
	if _, ok := ParseTunnelWorkerCommand(map[string]any{"type": "remove-share", "shareId": ""}); ok {
		t.Fatal("empty remove-share accepted")
	}
	invalid := []map[string]any{
		{},
		withFields(shareSpecFixture(), map[string]any{"shareId": ""}),
		withFields(shareSpecFixture(), map[string]any{"shareId": 4}),
		withFields(shareSpecFixture(), map[string]any{"sessionId": 4}),
		withFields(shareSpecFixture(), map[string]any{"sessionTitle": 4}),
		withFields(shareSpecFixture(), map[string]any{"accessMode": "approval"}),
		withFields(shareSpecFixture(), map[string]any{"relay": 4}),
		withFields(shareSpecFixture(), map[string]any{"gatewayToken": 4}),
		withFields(shareSpecFixture(), map[string]any{"ownerDisplayName": 4}),
		withFields(shareSpecFixture(), map[string]any{"ownerProviderId": 4}),
		withFields(shareSpecFixture(), map[string]any{"ownerTenantId": 4}),
		withFields(shareSpecFixture(), map[string]any{"dshVersion": 4}),
		withFields(shareSpecFixture(), map[string]any{"platform": 4}),
		withFields(shareSpecFixture(), map[string]any{"platform": "darwin"}),
		withFields(shareSpecFixture(), map[string]any{"platform": "macOS"}),
		withFields(shareSpecFixture(), map[string]any{"platform": nil}),
		withFields(shareSpecFixture(), map[string]any{"platform": ""}),
		withFields(shareSpecFixture(), map[string]any{"ownerInstanceId": 4}),
		withFields(shareSpecFixture(), map[string]any{"ownerCredential": 4}),
		withFields(shareSpecFixture(), map[string]any{"expiresAt": 4}),
		withFields(shareSpecFixture(), map[string]any{"expiresAt": "banana"}),
		withFields(shareSpecFixture(), map[string]any{"allowsFork": "yes"}),
		withFields(shareSpecFixture(), map[string]any{"sessionMode": "fork-readonly"}),
		withFields(shareSpecFixture(), map[string]any{"allowedSubjectIds": "viewer"}),
		withFields(shareSpecFixture(), map[string]any{"allowedSubjectIds": []any{"viewer", ""}}),
		withFields(shareSpecFixture(), map[string]any{"allowedSubjectIds": []any{"viewer", 4}}),
		withFields(shareSpecFixture(), map[string]any{"connection": map[string]any{"mode": "carrier"}}),
		withFields(shareSpecFixture(), map[string]any{"connection": "relay"}),
	}
	for _, share := range invalid {
		if _, ok := ParseTunnelWorkerCommand(map[string]any{"type": "add-share", "registrationToken": registrationToken, "share": share}); ok {
			t.Fatalf("share spec accepted: %v", share)
		}
	}
	for _, share := range []any{nil, "share-one", []any{}} {
		if _, ok := ParseTunnelWorkerCommand(map[string]any{"type": "add-share", "registrationToken": registrationToken, "share": share}); ok {
			t.Fatalf("share %v accepted", share)
		}
	}
	allOptional := withFields(shareSpecFixture(), map[string]any{
		"ownerProviderId": "p", "ownerTenantId": "t", "dshVersion": "1.0.0", "ownerInstanceId": "i",
		"ownerCredential": "credential", "expiresAt": "2026-10-03T00:00:00.000Z", "allowsFork": true, "sessionMode": "write",
	})
	if _, ok := ParseTunnelWorkerCommand(map[string]any{"type": "add-share", "registrationToken": registrationToken, "share": allOptional}); !ok {
		t.Fatal("share spec with every optional field refused")
	}
	if _, ok := ParseTunnelWorkerCommand(map[string]any{"type": "add-share", "registrationToken": "not-a-token", "share": shareSpecFixture()}); ok {
		t.Fatal("invalid registration token accepted")
	}
	if _, ok := ParseTunnelWorkerCommand(nil); ok {
		t.Fatal("null command accepted")
	}
	for _, platform := range OwnerPlatforms {
		command, ok := ParseTunnelWorkerCommand(map[string]any{"type": "add-share", "registrationToken": registrationToken,
			"share": withFields(shareSpecFixture(), map[string]any{"platform": platform})})
		if !ok || command.Share.Platform == nil || *command.Share.Platform != platform {
			t.Fatalf("platform %s refused", platform)
		}
	}
	if command, ok := ParseTunnelWorkerCommand(map[string]any{"type": "add-share", "registrationToken": registrationToken,
		"share": shareSpecFixture()}); !ok || command.Share.Platform != nil {
		t.Fatal("absent platform did not read as absent")
	}
}

func TestTunnelWorkerEvents(t *testing.T) {
	if event, ok := ParseTunnelWorkerEvent(map[string]any{"type": "ready"}); !ok || event.Type != "ready" {
		t.Fatal("ready refused")
	}
	for _, kind := range []string{"share-connected", "share-closed"} {
		event, ok := ParseTunnelWorkerEvent(map[string]any{"type": kind, "registrationToken": registrationToken, "shareId": "share-one"})
		if !ok || event.Type != kind || event.ShareID != "share-one" {
			t.Fatalf("%s refused", kind)
		}
		if _, ok := ParseTunnelWorkerEvent(map[string]any{"type": kind, "registrationToken": "bad", "shareId": "share-one"}); ok {
			t.Fatalf("%s accepted a bad token", kind)
		}
		if _, ok := ParseTunnelWorkerEvent(map[string]any{"type": kind, "registrationToken": registrationToken, "shareId": ""}); ok {
			t.Fatalf("%s accepted an empty share id", kind)
		}
	}
	state := map[string]any{"type": "share-access-state", "version": 3, "accessMode": "selected",
		"allowedSubjectIds": []any{"viewer"}, "sessionMode": "view"}
	event, ok := ParseTunnelWorkerEvent(withFields(state, map[string]any{"registrationToken": registrationToken, "shareId": "share-one"}))
	if !ok || event.State == nil || event.State.Version != 3 {
		t.Fatal("share-access-state event refused")
	}
	if _, ok := ParseTunnelWorkerEvent(withFields(state, map[string]any{"registrationToken": "bad", "shareId": "share-one"})); ok {
		t.Fatal("share-access-state event accepted a bad token")
	}
	errorEvent := map[string]any{"type": "share-error", "registrationToken": registrationToken, "shareId": "share-one", "message": "nope"}
	if _, ok := ParseTunnelWorkerEvent(errorEvent); !ok {
		t.Fatal("share-error refused")
	}
	stopped := withFields(errorEvent, map[string]any{"reconnectStopped": true})
	if event, ok := ParseTunnelWorkerEvent(stopped); !ok || !event.ReconnectStopped {
		t.Fatal("share-error with reconnectStopped refused")
	}
	if _, ok := ParseTunnelWorkerEvent(withFields(errorEvent, map[string]any{"reconnectStopped": false})); ok {
		t.Fatal("share-error with reconnectStopped false accepted")
	}
	if _, ok := ParseTunnelWorkerEvent(map[string]any{"type": "share-error", "registrationToken": registrationToken, "shareId": "share-one"}); ok {
		t.Fatal("share-error without message accepted")
	}
	cancel := map[string]any{"type": "share-rpc-cancel", "registrationToken": registrationToken,
		"token": "request-token", "id": 2, "shareId": "share-one"}
	if _, ok := ParseTunnelWorkerEvent(cancel); !ok {
		t.Fatal("share-rpc-cancel refused")
	}
	actor := map[string]any{"providerId": "p", "tenantId": "t", "subjectId": "s"}
	request := map[string]any{"type": "share-rpc-request", "registrationToken": registrationToken, "token": "request-token",
		"id": 3, "shareId": "share-one", "body": map[string]any{"op": "call"}, "actor": actor}
	if event, ok := ParseTunnelWorkerEvent(request); !ok || event.ID != 3 {
		t.Fatal("share-rpc-request refused")
	}
	for _, malformed := range []map[string]any{
		withoutField(request, "body"),
		withFields(request, map[string]any{"actor": "actor"}),
		withFields(request, map[string]any{"token": ""}),
		withFields(request, map[string]any{"id": 0}),
		{"type": "future-event"},
	} {
		if _, ok := ParseTunnelWorkerEvent(malformed); ok {
			t.Fatalf("malformed event accepted: %v", malformed)
		}
	}
	if _, ok := ParseTunnelWorkerEvent(nil); ok {
		t.Fatal("null event accepted")
	}
}

func TestCommittedAuthorityParsing(t *testing.T) {
	state := map[string]any{"type": "share-access-state", "version": 3, "accessMode": "selected",
		"allowedSubjectIds": []any{"viewer"}, "sessionMode": "view"}
	parsed, ok := ParseShareAccessState(state)
	if !ok || parsed.Version != 3 || parsed.SessionMode != SessionModeView || len(parsed.AllowedSubjectIDs) != 1 {
		t.Fatalf("state = %+v %v", parsed, ok)
	}
	withOptionals := withFields(state, map[string]any{"version": 0, "accessMode": "open", "sessionMode": "write",
		"allowsFork": true, "allowedSubjectIds": []any{}, "expiresAt": "2026-10-03T00:00:00.000Z"})
	parsed, ok = ParseShareAccessState(withOptionals)
	if !ok || parsed.Version != 0 || parsed.AllowsFork == nil || !*parsed.AllowsFork || parsed.ExpiresAt == nil {
		t.Fatalf("state = %+v %v", parsed, ok)
	}
	invalid := []any{
		nil,
		withFields(state, map[string]any{"type": "share-rpc"}),
		withFields(state, map[string]any{"version": -1}),
		withFields(state, map[string]any{"version": 1.5}),
		withFields(state, map[string]any{"accessMode": "approval"}),
		withFields(state, map[string]any{"allowedSubjectIds": "viewer"}),
		withFields(state, map[string]any{"allowedSubjectIds": []any{""}}),
		withFields(state, map[string]any{"allowedSubjectIds": []any{4}}),
		withFields(state, map[string]any{"sessionMode": "fork-readonly"}),
		withFields(state, map[string]any{"allowsFork": "yes"}),
		withFields(state, map[string]any{"expiresAt": 4}),
		withFields(state, map[string]any{"expiresAt": "not-a-date"}),
	}
	for _, value := range invalid {
		if _, ok := ParseShareAccessState(value); ok {
			t.Fatalf("state accepted: %v", value)
		}
	}
	// The lifecycle snapshot is id-less and reaches the wire through
	// parseRelayFrame, while the gateway direction refuses it.
	text, _ := json.Marshal(state)
	if _, ok := ParseRelayFrame(string(text)); !ok {
		t.Fatal("relay refused a lifecycle snapshot")
	}
	if _, ok := ParseGatewayFrame(string(text)); ok {
		t.Fatal("gateway accepted a lifecycle snapshot")
	}
}

type recordingSocket struct {
	readyState int
	sent       []string
}

func (s *recordingSocket) ReadyState() int { return s.readyState }
func (s *recordingSocket) Send(data string) error {
	s.sent = append(s.sent, data)
	return nil
}

func TestWireHelpers(t *testing.T) {
	if fields := ViewerRequestFieldsOf(map[string]any{"op": "call", "id": 7.0}); fields.Op != "call" || fields.StreamID != "7" {
		t.Fatalf("fields = %+v", fields)
	}
	if fields := ViewerRequestFieldsOf(map[string]any{"op": 4.0, "id": "seven"}); fields.Op != "unknown" || fields.StreamID != "-" {
		t.Fatalf("fields = %+v", fields)
	}
	for _, body := range []any{nil, "text", 3.0} {
		if fields := ViewerRequestFieldsOf(body); fields.Op != "unknown" || fields.StreamID != "-" {
			t.Fatalf("fields = %+v", fields)
		}
	}
	open := &recordingSocket{readyState: 1}
	closed := &recordingSocket{readyState: 3}
	cancel := &ShareRpcCancelFrame{ID: 1}
	if err := SendFrame(open, cancel); err != nil {
		t.Fatal(err)
	}
	if err := SendFrame(closed, cancel); err != nil {
		t.Fatal(err)
	}
	if len(open.sent) != 1 || len(closed.sent) != 0 {
		t.Fatalf("sent = %v %v", open.sent, closed.sent)
	}
	if open.sent[0] != `{"type":"share-rpc-cancel","id":1}` {
		t.Fatalf("frame bytes = %q", open.sent[0])
	}
	if RawText([]byte("a")) != "a" {
		t.Fatal("RawText")
	}
}

func TestFrameByteOrderMatchesDSHObjectLiterals(t *testing.T) {
	status := 200
	response := &ShareRpcResFrame{ID: 7, Status: status, Body: map[string]any{"ok": true}, HasBody: true}
	bytes, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if string(bytes) != `{"type":"share-rpc-res","id":7,"status":200,"body":{"ok":true}}` {
		t.Fatalf("response bytes = %s", bytes)
	}
	session := "session-one"
	noFork := false
	view := SessionModeView
	spec := &TunnelShareSpec{ShareID: "share-one", SessionID: session, SessionTitle: "Title",
		Relay: "wss://relay.example", GatewayToken: "token-one", OwnerDisplayName: "Owner",
		SharePermissions: SharePermissions{AccessMode: AccessModeSelected, AllowedSubjectIDs: []string{"viewer"},
			AllowsFork: &noFork, SessionMode: &view},
		Connection: &ShareConnection{Mode: ConnectionRelay}}
	command := TunnelWorkerCommand{Type: "add-share", RegistrationToken: registrationToken, Share: spec}
	bytes, err = json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"type":"add-share","registrationToken":"` + registrationToken + `","share":{"shareId":"share-one","sessionId":"session-one",` +
		`"sessionTitle":"Title","accessMode":"selected","relay":"wss://relay.example","gatewayToken":"token-one",` +
		`"ownerDisplayName":"Owner","allowedSubjectIds":["viewer"],"allowsFork":false,"sessionMode":"view","connection":{"mode":"relay"}}}`
	if string(bytes) != want {
		t.Fatalf("command bytes = %s", bytes)
	}
}
