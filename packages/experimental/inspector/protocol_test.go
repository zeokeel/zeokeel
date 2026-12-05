// DSH tests/protocol.host.spec.ts and tests/shared-validation.host.spec.ts:
// versioned frame encodings, exact field order, and the protocol error text.

package inspector

import (
	"strings"
	"testing"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func TestSourceFramesEncodeDSHFieldOrder(t *testing.T) {
	appendFrame := SourceAppendFrame{
		SourceID: "source-1", Generation: "generation-1",
		FirstSequence: 3, DroppedBefore: 1,
		Records: []RecordInput{{MonotonicMs: 1.5, Topic: "a", Payload: sessionformat.NewObject("k", "v")}},
	}
	wantAppend := `{"v":0,"t":"source/append","sourceId":"source-1","generation":"generation-1","firstSequence":3,"droppedBefore":1,"records":[{"monotonicMs":1.5,"topic":"a","payload":{"k":"v"}}]}`
	if got := sessionformat.Stringify(appendFrame.Object()); got != wantAppend {
		t.Fatalf("append frame\ngot  %s\nwant %s", got, wantAppend)
	}

	open := SourceOpenFrame{
		Source: SourceDescriptor{
			SourceID: "host-1", Generation: "generation-1", Kind: "host", Label: "Host",
			TimeOriginMs: 1_700_000_000_000, Capabilities: []sessionformat.Value{},
		},
		Topics: []string{"*", "fetch/start"},
	}
	wantOpen := `{"v":0,"t":"source/open","source":{"sourceId":"host-1","generation":"generation-1","kind":"host","label":"Host","timeOriginMs":1700000000000,"capabilities":[]},"topics":["*","fetch/start"]}`
	if got := sessionformat.Stringify(open.Object()); got != wantOpen {
		t.Fatalf("open frame\ngot  %s\nwant %s", got, wantOpen)
	}

	replace := SourceReplaceFrame{SourceID: "s", Generation: "g", NextSequence: 1}
	wantReplace := `{"v":0,"t":"source/replace","sourceId":"s","generation":"g","nextSequence":1,"records":[]}`
	if got := sessionformat.Stringify(replace.Object()); got != wantReplace {
		t.Fatalf("replace frame\ngot  %s\nwant %s", got, wantReplace)
	}

	rejected := WorkerToSourceFrame{Type: SourceRejectedInvalidFrame, Rejected: &SourceRejectedFrame{
		Code: SourceRejectedInvalidFrame, Message: "bad",
	}}
	if got := sessionformat.Stringify(workerFrameValue(rejected)); got !=
		`{"v":0,"t":"source/rejected","code":"invalid-frame","message":"bad"}` {
		t.Fatalf("rejected frame = %s", got)
	}
}

func TestParseSourceFrameRebuildsAndRejectsUnknownFields(t *testing.T) {
	value, err := sessionformat.ParseJSON([]byte(`{"v":0,"t":"source/open","source":{"sourceId":"s","generation":"g","kind":"host","label":"Host","timeOriginMs":1,"capabilities":[]},"topics":["*"]}`))
	if err != nil {
		t.Fatal(err)
	}
	frame, err := ParseSourceFrame(value, 8)
	if err != nil {
		t.Fatal(err)
	}
	if frame.Open == nil || frame.Open.Source.Kind != "host" || len(frame.Open.Topics) != 1 {
		t.Fatalf("frame = %+v", frame.Open)
	}

	unknown, err := sessionformat.ParseJSON([]byte(`{"v":0,"t":"source/open","source":{},"topics":[],"extra":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseSourceFrame(unknown, 8); err == nil ||
		!strings.Contains(err.Error(), `inspector protocol: source/open frame has unknown field "extra"`) {
		t.Fatalf("unknown field error = %v", err)
	}

	version, _ := sessionformat.ParseJSON([]byte(`{"v":1,"t":"source/open"}`))
	if _, err := ParseSourceFrame(version, 8); err == nil ||
		!strings.Contains(err.Error(), "inspector protocol: unsupported version 1") {
		t.Fatalf("version error = %v", err)
	}

	// A Client capability payload is decoded before the Host rule applies, so an
	// incomplete client-runtime declaration fails on its own fields first.
	invalidCapability, _ := sessionformat.ParseJSON([]byte(`{"v":0,"t":"source/open","source":{"sourceId":"s","generation":"g","kind":"host","label":"Host","timeOriginMs":1,"capabilities":[{"type":"client-runtime"}]},"topics":[]}`))
	if _, err := ParseSourceFrame(invalidCapability, 8); err == nil ||
		!strings.Contains(err.Error(), "inspector protocol: invalid Client Runtime capability") {
		t.Fatalf("capability payload error = %v", err)
	}

	hostCapability, _ := sessionformat.ParseJSON([]byte(`{"v":0,"t":"source/open","source":{"sourceId":"s","generation":"g","kind":"host","label":"Host","timeOriginMs":1,"capabilities":[{"type":"client-runtime","origin":"https://example.test"}]},"topics":[]}`))
	if _, err := ParseSourceFrame(hostCapability, 8); err == nil ||
		!strings.Contains(err.Error(), "inspector protocol: Host sources cannot declare Client capabilities") {
		t.Fatalf("capability error = %v", err)
	}

	batch, _ := sessionformat.ParseJSON([]byte(`{"v":0,"t":"source/append","sourceId":"s","generation":"g","firstSequence":1,"droppedBefore":0,"records":[{},{},{}]}`))
	if _, err := ParseSourceFrame(batch, 2); err == nil ||
		!strings.Contains(err.Error(), "inspector protocol: source batch exceeds 2 records") {
		t.Fatalf("batch error = %v", err)
	}
}

func TestParseWorkerSourceFrameRecognisesClientFrames(t *testing.T) {
	value, err := sessionformat.ParseJSON([]byte(`{"v":0,"t":"source/append-acknowledged","sourceId":"s","generation":"g","nextSequence":7}`))
	if err != nil {
		t.Fatal(err)
	}
	frame, err := ParseWorkerSourceFrame(value)
	if err != nil {
		t.Fatal(err)
	}
	if frame.Acknowledged == nil || frame.Acknowledged.NextSequence != 7 {
		t.Fatalf("frame = %+v", frame)
	}

	clientFrame, err := sessionformat.ParseJSON([]byte(`{"v":0,"t":"client-runtime/request","sourceId":"s","generation":"g","requestId":"r","command":{"op":"evaluate","expression":"1"}}`))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseWorkerSourceFrame(clientFrame)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Type != "client-runtime/request" || parsed.Accepted != nil {
		t.Fatalf("client frame = %+v", parsed)
	}
}

func TestControlCodecsMatchDSHValidation(t *testing.T) {
	config, err := ParseWorkerConfig(WorkerConfig{
		Host: "127.0.0.1", StartPort: 0, TargetID: "t", ClientToken: "c",
		ClientOrigins: []string{}, MaxSourceFrameBytes: 1, MaxSourceRecordsPerFrame: 1,
		MaxRetainedRequests: 1, MaxJournalBytes: 1, ClientRuntimeTimeoutMs: 1,
		MaxClientSourceBytes: 1, MaxCordisNodes: 1, MaxDisconnectedCordisTrees: 0,
	}.Object())
	if err != nil || config.TargetID != "t" {
		t.Fatalf("config = %+v, %v", config, err)
	}
	wrongHost, _ := sessionformat.ParseJSON([]byte(`{"host":"0.0.0.0","startPort":0,"targetId":"t","clientToken":"c","clientOrigins":[],"maxSourceFrameBytes":1,"maxSourceRecordsPerFrame":1,"maxRetainedRequests":1,"maxJournalBytes":1,"clientRuntimeTimeoutMs":1,"maxCordisNodes":1,"maxDisconnectedCordisTrees":0,"maxClientSourceBytes":1}`))
	if _, err := ParseWorkerConfig(wrongHost); err == nil ||
		!strings.Contains(err.Error(), "inspector protocol: Worker host must be 127.0.0.1") {
		t.Fatalf("host error = %v", err)
	}

	bootstrap, err := ParseClientBootstrap(ClientBootstrap{
		Endpoint: "ws://127.0.0.1:9230/ingest", Protocol: "p",
		MaxQueuedRecords: 1, MaxQueuedBytes: 1, MaxRecordsPerFrame: 1, MaxFrameBytes: 1,
		ReconnectBaseMs: 1, ReconnectMaxMs: 2, QueryTimeoutMs: 1,
		MaxRuntimeObjectsPerSession: 1, MaxRuntimePropertiesPerResult: 1,
		MaxClientSourceBytes: 1, MaxCordisNodes: 1,
	}.Object())
	if err != nil || bootstrap.ReconnectMaxMs != 2 {
		t.Fatalf("bootstrap = %+v, %v", bootstrap, err)
	}
	if _, err := ParseClientBootstrap(ClientBootstrap{
		Endpoint: "ws://example.com/ingest", Protocol: "p",
		MaxQueuedRecords: 1, MaxQueuedBytes: 1, MaxRecordsPerFrame: 1, MaxFrameBytes: 1,
		ReconnectBaseMs: 1, ReconnectMaxMs: 2, QueryTimeoutMs: 1,
		MaxRuntimeObjectsPerSession: 1, MaxRuntimePropertiesPerResult: 1,
		MaxClientSourceBytes: 1, MaxCordisNodes: 1,
	}.Object()); err == nil || !strings.Contains(err.Error(), "endpoint must use ws on 127.0.0.1") {
		t.Fatalf("endpoint error = %v", err)
	}

	workerControl, err := ParseWorkerControl(WorkerReady{Host: "127.0.0.1", Port: 9_230, TargetID: "t"}.Object())
	if err != nil || workerControl.Ready == nil || workerControl.Ready.Port != 9_230 {
		t.Fatalf("ready = %+v, %v", workerControl, err)
	}
	if err := ParseHostControl(sessionformat.NewObject("type", "shutdown")); err != nil {
		t.Fatal(err)
	}
	if err := ParseHostControl(sessionformat.NewObject("type", "restart")); err == nil ||
		!strings.Contains(err.Error(), "inspector protocol: unknown Host control message") {
		t.Fatalf("host control error = %v", err)
	}
}
