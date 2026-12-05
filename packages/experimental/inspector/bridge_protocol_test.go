// Exact wire behaviour of the Client Runtime and source-catalog codecs, the
// Server-Sent Events parser, and the query peer's admission rules.

package inspector

import (
	"strings"
	"testing"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func parseValue(t *testing.T, text string) sessionformat.Value {
	t.Helper()
	value, err := sessionformat.ParseJSON([]byte(text))
	if err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return value
}

func TestClientRuntimeCommandCodecRoundTrips(t *testing.T) {
	command, err := ParseClientRuntimeCommand(parseValue(t,
		`{"op":"evaluate","expression":"1+1","objectGroup":"console","returnByValue":true,"timeoutMs":1000}`))
	if err != nil {
		t.Fatal(err)
	}
	if command.Op != "evaluate" || command.Expression != "1+1" || command.ObjectGroup == nil ||
		*command.ObjectGroup != "console" || command.ReturnByValue == nil || !*command.ReturnByValue ||
		command.TimeoutMs == nil || *command.TimeoutMs != 1_000 {
		t.Fatalf("command = %+v", command)
	}
	if encoded := sessionformat.Stringify(command.Object()); encoded !=
		`{"op":"evaluate","expression":"1+1","objectGroup":"console","returnByValue":true,"timeoutMs":1000}` {
		t.Fatalf("encoded = %s", encoded)
	}

	if _, err := ParseClientRuntimeCommand(parseValue(t,
		`{"op":"evaluate","expression":"1","unknown":true}`)); err == nil ||
		!strings.Contains(err.Error(), `evaluate command has unknown field "unknown"`) {
		t.Fatalf("unknown field error = %v", err)
	}
	if _, err := ParseClientRuntimeCommand(parseValue(t, `{"op":"nope"}`)); err == nil ||
		!strings.Contains(err.Error(), `inspector protocol: unknown Client Runtime command "nope"`) {
		t.Fatalf("unknown command error = %v", err)
	}
	call, err := ParseClientRuntimeCommand(parseValue(t,
		`{"op":"call-function","functionDeclaration":"function () {}","arguments":[{"kind":"undefined"},`+
			`{"kind":"object","handle":"h1"},{"kind":"value","value":[1]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !call.HasArguments || len(call.Arguments) != 3 ||
		call.Arguments[0].Kind != "undefined" || call.Arguments[1].Handle != "h1" {
		t.Fatalf("call = %+v", call)
	}
}

func TestClientRuntimeResultValidation(t *testing.T) {
	result, err := ParseClientRuntimeResult(parseValue(t,
		`{"op":"evaluate","completion":{"result":{"descriptor":{"type":"number","value":2}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.Completion == nil || result.Completion.Result.Descriptor.Type != "number" {
		t.Fatalf("result = %+v", result)
	}

	invalidCases := []struct {
		payload string
		message string
	}{
		{`{"op":"evaluate","completion":{"result":{"descriptor":{"type":"number","value":1,"unserializableValue":"NaN"}}}}`,
			"invalid number RemoteObject representation"},
		{`{"op":"evaluate","completion":{"result":{"descriptor":{"type":"object","value":"x","subtype":"null"}}}}`,
			"invalid null RemoteObject representation"},
		{`{"op":"get-properties","properties":[{"name":"v","configurable":true,"enumerable":true,` +
			`"value":{"descriptor":{"type":"number","value":1}},"get":{"descriptor":{"type":"undefined"}}}]}`,
			"property descriptor mixes data and accessor fields"},
		{`{"op":"release-object","handle":"x"}`, "release-object result has unknown field \"handle\""},
	}
	for _, invalid := range invalidCases {
		if _, err := ParseClientRuntimeResult(parseValue(t, invalid.payload)); err == nil ||
			!strings.Contains(err.Error(), invalid.message) {
			t.Fatalf("%s: error = %v", invalid.payload, err)
		}
	}
}

func TestClientSourceCodecRoundTrips(t *testing.T) {
	body := "aGVsbG8="
	result, err := ParseClientSourceResult(parseValue(t,
		`{"op":"get-content-chunk","scriptKey":"s1","content":"source","available":true,`+
			`"offset":0,"nextOffset":5,"data":"`+body+`","eof":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Available || result.NextOffset != 5 || result.Data != body || !result.EOF {
		t.Fatalf("result = %+v", result)
	}
	if _, err := ParseClientSourceResult(parseValue(t,
		`{"op":"get-content-chunk","scriptKey":"s1","content":"source","available":true,`+
			`"offset":0,"nextOffset":5,"data":"not base64!","eof":true}`)); err == nil ||
		!strings.Contains(err.Error(), "invalid Client source chunk data") {
		t.Fatalf("base64 error = %v", err)
	}
	command, err := ParseClientSourceCommand(parseValue(t,
		`{"op":"get-content-chunk","scriptKey":"s1","content":"source-map","offset":0,"maxBytes":4096}`))
	if err != nil {
		t.Fatal(err)
	}
	if encoded := sessionformat.Stringify(command.Object()); encoded !=
		`{"op":"get-content-chunk","scriptKey":"s1","content":"source-map","offset":0,"maxBytes":4096}` {
		t.Fatalf("encoded = %s", encoded)
	}
	if _, err := ParseClientSourceCommand(parseValue(t,
		`{"op":"get-content-chunk","scriptKey":"s1","content":"source","offset":0,"maxBytes":0}`)); err == nil ||
		!strings.Contains(err.Error(), "maxBytes must be a positive safe integer") {
		t.Fatalf("maxBytes error = %v", err)
	}
}

func TestClientConsoleEventFrameParsing(t *testing.T) {
	frame, err := ParseClientConsoleEventFrame(parseValue(t,
		`{"v":0,"t":"client-console/event","sourceId":"s1","generation":"g1","sessionId":"x",`+
			`"event":{"type":"console-api","event":{"type":"log","timestamp":12.5,`+
			`"arguments":[{"descriptor":{"type":"string","value":"hi"}}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if frame.Event.Type != "console-api" || frame.Event.API == nil ||
		len(frame.Event.API.Arguments) != 1 || frame.SessionID != "x" {
		t.Fatalf("frame = %+v", frame)
	}
	if _, err := ParseClientConsoleEventFrame(parseValue(t,
		`{"v":0,"t":"client-console/event","sourceId":"s1","generation":"g1","sessionId":"x",`+
			`"event":{"type":"console-api","event":{"type":"nope","timestamp":1,"arguments":[]}}}`)); err == nil ||
		!strings.Contains(err.Error(), "invalid Console API event") {
		t.Fatalf("console type error = %v", err)
	}
}

func TestEventSourceParserStreamsMessages(t *testing.T) {
	parser := NewInspectorEventSourceParser()
	if messages := parser.Push([]byte("event: update\ndata: one\n")); len(messages) != 0 {
		t.Fatalf("partial messages = %+v", messages)
	}
	messages := parser.Push([]byte("data: two\r\n\r\n"))
	if len(messages) != 1 || messages[0].EventName != "update" || messages[0].Data != "one\ntwo" {
		t.Fatalf("messages = %+v", messages)
	}
	// A comment line and an unknown field are ignored; ids are carried.
	parser.Push([]byte(": ping\nid: 7\ndata: three\n\n"))
	messages = parser.Push([]byte("\n"))
	if len(messages) != 0 {
		t.Fatalf("empty event produced %+v", messages)
	}
	messages = parser.Push([]byte("id: 8\ndata: four\n\n"))
	if len(messages) != 1 || messages[0].EventName != "message" || messages[0].EventID != "8" {
		t.Fatalf("messages = %+v", messages)
	}
}

func TestQueryPeerRejectsStaleGenerations(t *testing.T) {
	reader := StaticCordisRuntimeTreeReader{Read: func() (CordisRuntimeTree, error) {
		return CordisRuntimeTree{}, nil
	}}
	router := NewInspectorQueryRouter(reader, 4_096)
	responses := make(chan QueryResponseFrame, 4)
	peer := router.Open(InspectorQueryPeerTransport{
		Send:  func(frame QueryResponseFrame) { responses <- frame },
		Close: func(int, string) {},
	})
	peer.Accept("s1", "g1")
	if !peer.Receive(parseValue(t,
		`{"v":0,"t":"query/request","sourceId":"s1","generation":"g1","requestId":"r1","query":{"op":"cordis-tree/get"}}`)) {
		t.Fatal("query request was not consumed")
	}
	response := <-responses
	if !response.OK || response.Result == nil || response.Result.Op != QueryCordisTreeGet {
		t.Fatalf("response = %+v", response)
	}
	peer.Receive(parseValue(t,
		`{"v":0,"t":"query/request","sourceId":"s1","generation":"g0","requestId":"r2","query":{"op":"cordis-tree/get"}}`))
	stale := <-responses
	if stale.OK || stale.Error == nil || stale.Error.Code != QueryErrorStaleSource {
		t.Fatalf("stale response = %+v", stale)
	}
	peer.Revoke("s1", "g1")
	peer.Receive(parseValue(t,
		`{"v":0,"t":"query/request","sourceId":"s1","generation":"g1","requestId":"r3","query":{"op":"cordis-tree/get"}}`))
	if revoked := <-responses; revoked.OK || revoked.Error == nil || revoked.Error.Code != QueryErrorStaleSource {
		t.Fatalf("revoked response = %+v", revoked)
	}
	router.Close()
}

func TestNetworkStoreRetainsBodiesAndEvicts(t *testing.T) {
	store := NewNetworkStore(NetworkStoreOptions{MaxRetainedRequests: 1, MaxJournalBytes: 1_024})
	source := SourceDescriptor{SourceID: "s1", Generation: "g1", Kind: SourceKindClient, Label: "Client", TimeOriginMs: 1}
	events := make([]NetworkStoreEvent, 0, 8)
	store.Subscribe(func(event NetworkStoreEvent) { events = append(events, event) })
	body := sessionformat.Stringify([]byte("hello"))
	_ = body
	store.Append(source, []IngestedRecord{
		{RecordInput: RecordInput{MonotonicMs: 1, Topic: "fetch/start", Payload: parseValue(t,
			`{"requestId":"r1","url":"https://page.test/","method":"GET","headers":[],"hasBody":false,"wallTimeMs":1}`)}},
		{RecordInput: RecordInput{MonotonicMs: 2, Topic: "fetch/response", Payload: parseValue(t,
			`{"requestId":"r1","url":"https://page.test/","status":200,"statusText":"OK","headers":[],"mimeType":"text/plain"}`)}},
		{RecordInput: RecordInput{MonotonicMs: 3, Topic: "fetch/response-body-chunk", Payload: parseValue(t,
			`{"requestId":"r1","data":"aGVsbG8="}`)}},
	})
	captured, err := store.ResponseBody("s1:g1:r1")
	if err != nil {
		t.Fatal(err)
	}
	if string(captured.Bytes) != "hello" || captured.Complete {
		t.Fatalf("captured = %+v", captured)
	}
	if _, err := store.ResponseBody("missing"); err == nil ||
		!strings.Contains(err.Error(), "No resource with given identifier: missing") {
		t.Fatalf("missing error = %v", err)
	}
	// A second request evicts the first because only one request is retained.
	store.Append(source, []IngestedRecord{
		{RecordInput: RecordInput{MonotonicMs: 4, Topic: "fetch/start", Payload: parseValue(t,
			`{"requestId":"r2","url":"https://page.test/2","method":"GET","headers":[],"hasBody":false,"wallTimeMs":2}`)}},
	})
	evicted := false
	for _, event := range events {
		if event.Type == NetworkEventRequestEvicted && event.RequestKey == "s1:g1:r1" {
			evicted = true
		}
	}
	if !evicted {
		t.Fatalf("no eviction event: %+v", events)
	}
	if _, err := store.RequestBody("s1:g1:r1"); err == nil {
		t.Fatal("evicted request is still readable")
	}
	store.Dispose()
}
