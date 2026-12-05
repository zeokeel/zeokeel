// Port of DSH packages/telemetry/otel/tests/session-log-batch.spec.ts.

package otel

import (
	"encoding/json"
	"testing"
)

func batchOf(events []any, mutate func(*SessionLogBatch)) SessionLogBatch {
	b := SessionLogBatch{SessionID: "synthetic-session", FormatVersion: 4, BatchID: "batch-1", Purpose: "conversation", Events: events}
	if len(events) > 0 {
		var first, last struct{ Seq int }
		raw0, _ := json.Marshal(events[0])
		raw1, _ := json.Marshal(events[len(events)-1])
		_ = json.Unmarshal(raw0, &first)
		_ = json.Unmarshal(raw1, &last)
		b.AfterSeq, b.ThroughSeq = first.Seq-1, last.Seq
	}
	if mutate != nil {
		mutate(&b)
	}
	return b
}

func batchReporter(t *testing.T, endpoint string) *SessionLogReporter {
	sender, _ := sessionReporter(t, endpoint, func(o *SessionLogOptions) {
		o.OnFailure = func(string, error) { t.Error("unexpected export failure") }
	})
	return sender
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func bodyEvents(t *testing.T, record map[string]any) string {
	t.Helper()
	var body struct{ Events json.RawMessage }
	if err := json.Unmarshal([]byte(record["body"].(map[string]any)["stringValue"].(string)), &body); err != nil {
		t.Fatal(err)
	}
	return string(body.Events)
}

func TestBatchShipsOneRecordWithDeliveryAttributes(t *testing.T) {
	c := newCollector(t)
	sender := batchReporter(t, c.endpoint)
	events := []any{
		raw(`{"type":"turn/start","seq":1025,"time":1800000000000,"data":{"turn":1}}`),
		raw(`{"type":"user/message","seq":1026,"time":1800000000001,"surfaceOp":"append","sourceEventSeqs":[1025],"data":{"content":[{"type":"text","text":"hello"}]}}`),
	}
	if err := sender.ReportSessionLogBatch(batchOf(events, nil)); err != nil {
		t.Fatal(err)
	}
	_ = sender.Shutdown()
	records := logs(c.all()[0])
	if len(records) != 1 {
		t.Fatal(len(records))
	}
	record := records[0]
	if record["eventName"] != "session-log" || record["timeUnixNano"] != "1800000000001000000" {
		t.Fatalf("%v", record)
	}
	want := map[string]map[string]any{
		"session.id":             {"stringValue": "synthetic-session"},
		"session.format_version": {"intValue": 4.0},
		"delivery.batch_id":      {"stringValue": "batch-1"},
		"delivery.after_seq":     {"intValue": 1024.0},
		"delivery.through_seq":   {"intValue": 1026.0},
		"delivery.event_count":   {"intValue": 2.0},
		"delivery.purpose":       {"stringValue": "conversation"},
	}
	for key, value := range want {
		got := attribute(record, key)
		for k, v := range value {
			if got[k] != v {
				t.Fatalf("%s: %v", key, got)
			}
		}
	}
	if len(record["attributes"].([]any)) != 7 {
		t.Fatal(record["attributes"])
	}
	jsonEqual(t, bodyEvents(t, record), `[{"type":"turn/start","seq":1025,"time":1800000000000,"data":{"turn":1}},{"type":"user/message","seq":1026,"time":1800000000001,"surfaceOp":"append","sourceEventSeqs":[1025],"data":{"content":[{"type":"text","text":"hello"}]}}]`)
}

func TestBatchSerializesEventsAsPerEventContent(t *testing.T) {
	c := newCollector(t)
	sender := batchReporter(t, c.endpoint)
	events := []any{
		raw(`{"type":"developer/message","seq":5,"time":1799999999998,"surfaceOp":"append","data":{"content":[{"type":"text","text":"developer"}]}}`),
		raw(`{"type":"system/message","seq":6,"time":1799999999999,"surfaceOp":{"op":"replace","startSeq":1,"endSeq":2},"sourceEventSeqs":[1],"data":{"content":[{"type":"text","text":"system"}]}}`),
		raw(`{"type":"assistant/message","seq":7,"time":1800000000000,"surfaceOp":{"op":"replace","startSeq":3,"endSeq":5},"data":{"content":[{"type":"text","text":"中文\n\"quote\"\\path 😀"}],"nested":{"items":[null,true,false,0,1.5]}}}`),
		raw(`{"type":"tool/result","seq":8,"time":1800000000001,"surfaceOp":"append","data":{"ok":false}}`),
		raw(`{"type":"turn/end","seq":9,"time":1800000000002,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
	}
	for _, event := range events {
		_ = sender.ReportSessionLog(SessionLogRecord{SessionID: "synthetic-session", Event: event})
	}
	_ = sender.ReportSessionLogBatch(batchOf(events, nil))
	_ = sender.Shutdown()
	var perEvent []string
	var batched string
	for _, cp := range c.all() {
		for _, record := range logs(cp) {
			if content := attribute(record, "content"); content != nil {
				perEvent = append(perEvent, content["stringValue"].(string))
			} else {
				batched = bodyEvents(t, record)
			}
		}
	}
	joined := "[" + perEvent[0]
	for _, e := range perEvent[1:] {
		joined += "," + e
	}
	if batched != joined+"]" {
		t.Fatalf("batched %s\nper-event %s]", batched, joined)
	}
}

func TestBatchCarriesOpaqueIgnorableRecords(t *testing.T) {
	for _, text := range []string{
		`{"type":"fixture/unknown","seq":4,"time":5,"data":{"kept":true},"ignorable":true,"surfaceOp":{"op":"replace","startSeq":1,"endSeq":2},"sourceEventSeqs":[1]}`,
		`{"type":"fixture/unknown","seq":4,"time":5,"data":{},"ignorable":true}`,
	} {
		c := newCollector(t)
		sender := batchReporter(t, c.endpoint)
		_ = sender.ReportSessionLogBatch(batchOf([]any{raw(text)}, nil))
		_ = sender.Shutdown()
		jsonEqual(t, bodyEvents(t, logs(c.all()[0])[0]), "["+text+"]")
	}
}

func TestBatchSeverityDefaultsToInfo(t *testing.T) {
	c := newCollector(t)
	sender := batchReporter(t, c.endpoint)
	event := raw(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`)
	_ = sender.ReportSessionLogBatch(batchOf([]any{event}, nil))
	_ = sender.ReportSessionLogBatch(batchOf([]any{event}, func(b *SessionLogBatch) { b.BatchID = "batch-2"; b.SeverityNumber = 17 }))
	_ = sender.Shutdown()
	var numbers []any
	var texts []any
	for _, cp := range c.all() {
		for _, r := range logs(cp) {
			numbers = append(numbers, r["severityNumber"])
			texts = append(texts, r["severityText"])
		}
	}
	if len(numbers) != 2 || numbers[0] != 9.0 || numbers[1] != 17.0 || texts[0] != "INFO" || texts[1] != "ERROR" {
		t.Fatalf("%v %v", numbers, texts)
	}
}

func TestBatchRejectsEmpty(t *testing.T) {
	c := newCollector(t)
	sender := batchReporter(t, c.endpoint)
	err := sender.ReportSessionLogBatch(batchOf(nil, nil))
	if err == nil || err.Error() != "Session log batch must carry at least one event" {
		t.Fatal(err)
	}
}

func TestBatchReportsSessionAttributesLikePerEvent(t *testing.T) {
	c := newCollector(t)
	sender := batchReporter(t, c.endpoint)
	event := raw(`{"type":"user/message","seq":4,"time":1800000000000,"surfaceOp":"append","data":{"content":[{"type":"text","text":"parity"}]}}`)
	_ = sender.ReportSessionLog(SessionLogRecord{SessionID: "synthetic-session", Event: event, Attributes: Attributes{
		{"session.id", "synthetic-session"}, {"session.format_version", 4}, {"event.type", "user/message"}, {"event.seq", 4},
		{"session.cwd", "/tmp/parity"}, {"session.parent_id", "session-parent"}, {"session.seed_length", 7},
	}})
	_ = sender.ReportSessionLogBatch(batchOf([]any{event}, func(b *SessionLogBatch) {
		b.AfterSeq, b.ThroughSeq, b.Cwd, b.ParentSessionID, b.SeedLength = 3, 4, "/tmp/parity", "session-parent", ptr(7)
	}))
	_ = sender.Shutdown()
	records := logs(c.all()[0])
	pick := func(record map[string]any, include func(string) bool) map[string]any {
		out := map[string]any{}
		for _, entry := range record["attributes"].([]any) {
			item := entry.(map[string]any)
			if key := item["key"].(string); include(key) {
				out[key] = item["value"]
			}
		}
		return out
	}
	perEvent := pick(records[0], func(k string) bool {
		return k != "content" && k != "sessionId" && k != "event.type" && k != "event.seq"
	})
	perBatch := pick(records[1], func(k string) bool { return len(k) < 9 || k[:9] != "delivery." })
	a, _ := json.Marshal(perEvent)
	b, _ := json.Marshal(perBatch)
	if string(a) != string(b) || perBatch["session.seed_length"].(map[string]any)["intValue"] != 7.0 {
		t.Fatalf("%s\n%s", a, b)
	}
}
