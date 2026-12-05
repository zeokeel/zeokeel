// Port of DSH packages/core/session/tests/repair.spec.ts.

package session

import (
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const liveToolRequests = `{"type":"assistant/message","seq":21,"time":110,"surfaceOp":"append","data":{"turn":3,"step":2,"stream":[],"message":{"role":"assistant","id":"m","content":[{"type":"tool-call","id":"started","name":"bash","arguments":"{}"},{"type":"tool-call","id":"pending","name":"bash","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}}}}`

func TestToolCallRecoveryLiveStep(t *testing.T) {
	recovery := NewToolCallRecovery("")
	if len(recovery.Results()) != 0 {
		t.Fatal("empty")
	}
	recovery.Observe(ev(t, `{"type":"step/start","seq":20,"time":100,"data":{"turn":3,"step":2}}`))
	recovery.Observe(ev(t, liveToolRequests))
	recovery.Observe(ev(t, `{"type":"tool/call","seq":22,"time":120,"data":{"turn":3,"step":2,"callId":"started","name":"bash","arguments":"{}"}}`))
	results := recovery.Results()
	if len(results) != 2 {
		t.Fatal(results)
	}
	if results[0].Seq != 23 || results[0].Time != 120 || get(get(results[0].Data, "error"), "code") != ToolOutcomeUnknown ||
		sf.Stringify(seqValues(results[0].SourceEventSeqs)) != "[22]" {
		t.Fatal(sf.Stringify(results[0].ToObject()))
	}
	if results[1].Seq != 24 || get(get(results[1].Data, "error"), "code") != ToolNotStarted || results[1].SourceEventSeqs != nil {
		t.Fatal(sf.Stringify(results[1].ToObject()))
	}
	for index, event := range results {
		recovery.Observe(event)
		if len(recovery.Results()) != len(results)-index-1 {
			t.Fatal("results must shrink as commits arrive")
		}
	}
}

func TestToolCallRecoveryIgnoresMismatchedResults(t *testing.T) {
	for _, c := range []struct {
		kind       string
		turn, step int
	}{{"replacement", 3, 2}, {"other turn", 2, 2}, {"other step", 3, 1}} {
		recovery := NewToolCallRecovery("")
		recovery.Observe(ev(t, liveToolRequests))
		surface := `"surfaceOp":"append"`
		if c.kind == "replacement" {
			surface = `"surfaceOp":{"op":"replace","startSeq":10,"endSeq":10},"sourceEventSeqs":[10]`
		}
		recovery.Observe(ev(t, `{"type":"tool/result","seq":22,"time":120,`+surface+`,"data":{"turn":`+itoa(c.turn)+`,"step":`+itoa(c.step)+`,"message":{"role":"tool","id":"r","content":[{"type":"text","text":"old result"}],"source":{"kind":"tool","callId":"started"},"toolCallId":"started","isError":false}}}`))
		if got := recovery.Results(); len(got) != 2 {
			t.Fatalf("%s: %d", c.kind, len(got))
		}
	}
}

func TestOpenTurnClosers(t *testing.T) {
	for _, cause := range []OpenTurnCloseCause{CloseInterrupted, CloseForked} {
		balanced := evs(t, turnStart(0), `{"type":"turn/end","seq":1,"time":1,"data":{"turn":1,"reason":{"kind":"completed"}}}`)
		if len(OpenTurnClosers(balanced, cause)) != 0 || len(OpenTurnClosers(nil, cause)) != 0 {
			t.Fatal("balanced/empty")
		}
		closers := OpenTurnClosers(evs(t, turnStart(0)), cause)
		eqStrings(t, types(closers), []string{"turn/end"})
		if closers[0].Seq != 1 || sf.Stringify(get(closers[0].Data, "reason")) != `{"kind":"`+string(cause)+`"}` {
			t.Fatal(sf.Stringify(closers[0].ToObject()))
		}
		closers = OpenTurnClosers(evs(t, turnStart(0), `{"type":"step/start","seq":1,"time":1,"data":{"turn":1,"step":1}}`), cause)
		eqStrings(t, types(closers), []string{"step/end", "turn/end"})
		if closers[0].Seq != 2 || closers[1].Seq != 3 {
			t.Fatal("seqs")
		}
		closers = OpenTurnClosers(evs(t,
			`{"type":"turn/start","seq":0,"time":0,"data":{"turn":2}}`,
			`{"type":"step/start","seq":1,"time":1,"data":{"turn":2,"step":1}}`,
			`{"type":"assistant/message","seq":2,"time":2,"surfaceOp":"append","data":{"turn":2,"step":1,"stream":[],"message":{"role":"assistant","id":"a","content":[{"type":"text","text":"calling a tool"},{"type":"tool-call","id":"call-1","name":"bash","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}}}}`,
		), cause)
		eqStrings(t, types(closers), []string{"tool/result", "step/end", "turn/end"})
		result := closers[0]
		message := get(result.Data, "message")
		if get(message, "id") != string(cause)+"-tool-result-call-1-3" || get(message, "toolCallId") != "call-1" || get(message, "isError") != true ||
			get(get(result.Data, "error"), "code") != ToolNotStarted {
			t.Fatal(sf.Stringify(result.Data))
		}
		text, _ := get(get(message, "content").([]sf.Value)[0], "text").(string)
		if cause == CloseForked != strings.HasPrefix(text, "The history inherited by this branch has no record") {
			t.Fatal(text)
		}
		// DSH member order of the synthetic record.
		raw, _ := result.MarshalJSON()
		if !strings.Contains(string(raw), `"data":{"turn":2,"step":1,"message":{"id":"`) || !strings.HasSuffix(string(raw), `,"surfaceOp":"append"}`) {
			t.Fatal(string(raw))
		}
		closers = OpenTurnClosers(evs(t,
			`{"type":"turn/start","seq":0,"time":0,"data":{"turn":2}}`,
			`{"type":"step/start","seq":1,"time":1,"data":{"turn":2,"step":1}}`,
			`{"type":"assistant/message","seq":2,"time":2,"surfaceOp":"append","data":{"turn":2,"step":1,"stream":[],"message":{"role":"assistant","id":"a","content":[{"type":"tool-call","id":"call-1","name":"bash","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}}}}`,
			`{"type":"tool/result","seq":3,"time":3,"surfaceOp":"append","data":{"turn":2,"step":1,"message":{"role":"tool","id":"r","content":[{"type":"text","text":"ok"}],"source":{"kind":"tool","callId":"call-1"},"toolCallId":"call-1","isError":false}}}`,
		), cause)
		eqStrings(t, types(closers), []string{"step/end", "turn/end"})
	}
}

func TestInterruptedTurnClosersResumeIntoValidSession(t *testing.T) {
	events := evs(t,
		`{"type":"turn/start","seq":0,"time":0,"data":{"turn":1}}`,
		`{"type":"step/start","seq":1,"time":1,"data":{"turn":1,"step":1}}`,
		`{"type":"assistant/message","seq":2,"time":2,"surfaceOp":"append","data":{"turn":1,"step":1,"stream":[],"message":{"role":"assistant","id":"a","content":[{"type":"tool-call","id":"c","name":"bash","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}}}}`,
		`{"type":"tool/call","seq":3,"time":3,"data":{"turn":1,"step":1,"callId":"c","name":"bash","arguments":"{}"}}`,
	)
	all := append(events, InterruptedTurnClosers(events)...)
	s, err := NewSession("resumed", all, nil, nil, nil)
	mustOK(t, err)
	messages, err := s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 2 || messages[1].Role != "tool" || messages[1].ToolCallID != "c" {
		t.Fatal(messages)
	}
}
