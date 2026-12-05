// Port of selected cases from DSH packages/core/session/tests/surface.spec.ts,
// message-projections.spec.ts, developer-header.spec.ts and
// derived-cache.spec.ts.

package session

import (
	"errors"
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func toolResult(seq int, callID, text string, extra string) string {
	return `{"type":"tool/result","seq":` + itoa(seq) + `,"time":0,` + extra + `"data":{"turn":1,"step":1,"message":{"role":"tool","id":"r` + itoa(seq) + `","content":[{"type":"text","text":"` + text + `"}],"source":{"kind":"tool","callId":"` + callID + `"},"toolCallId":"` + callID + `","isError":false}}}`
}

func TestFoldSurfaceReplacements(t *testing.T) {
	events := evs(t, userEvent(0), userEvent(1), userEvent(2),
		`{"type":"user/message","seq":3,"time":0,"data":`+userMsgID("summary")+`,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1},"sourceEventSeqs":[0,1]}`)
	result, err := FoldSurface(events, nil)
	mustOK(t, err)
	if !reflect.DeepEqual(result.Nodes, seqsOf(3, 2)) || len(result.Replacements) != 1 || !reflect.DeepEqual(result.Replacements[0].ShadowedSeqs, seqsOf(0, 1)) {
		t.Fatal(result)
	}
	missing := evs(t, userEvent(0), userEvent(1),
		`{"type":"user/message","seq":2,"time":0,"data":`+userMsgID("s")+`,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1},"sourceEventSeqs":[0]}`)
	_, err = FoldSurface(missing, nil)
	mustErr(t, err, "surface replace: sourceEventSeqs must include every shadowed surface node; missing 1")
	for _, c := range []struct{ op, want string }{
		{`{"op":"replace","startSeq":5,"endSeq":0}`, "startSeq and endSeq must reference earlier events"},
		{`{"op":"replace","startSeq":1,"endSeq":0}`, "surface replace: start seq 1 (index 1) is after end seq 0 (index 0)"},
		{`{"op":"replace","startSeq":0,"endSeq":-0}`, "carries an invalid replace surfaceOp"},
		{`{"op":"splice","startSeq":0,"endSeq":0}`, "carries an invalid replace surfaceOp"},
		{`7`, "carries an invalid surfaceOp"},
	} {
		events := evs(t, userEvent(0), userEvent(1), `{"type":"user/message","seq":2,"time":0,"data":`+userMsgID("s")+`,"surfaceOp":`+c.op+`,"sourceEventSeqs":[0,1]}`)
		_, err := FoldSurface(events, nil)
		mustErr(t, err, c.want)
	}
	_, err = FoldSurface(evs(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1},"sourceEventSeqs":[0]}`), nil)
	mustErr(t, err, `session event "turn/start" is not surface-eligible and cannot carry sourceEventSeqs`)
	_, err = FoldSurface(evs(t, `{"type":"plugin:x","seq":0,"time":0,"data":{},"surfaceOp":42,"ignorable":true}`), nil)
	mustOK(t, err)
}

func TestToolResultRewrites(t *testing.T) {
	base := []string{toolResult(0, "c", "long", `"surfaceOp":"append",`), toolResult(1, "d", "other", `"surfaceOp":"append",`)}
	ok := append(base, toolResult(2, "c", "short", `"surfaceOp":{"op":"replace","startSeq":0,"endSeq":0},"sourceEventSeqs":[0],`))
	// The replacement keeps every non-content field: same id would differ, so build it explicitly.
	events := evs(t, ok...)
	_, err := FoldSurface(events, nil)
	mustErr(t, err, "tool/result surface replacement may change only content")
	same := ev(t, `{"type":"tool/result","seq":2,"time":0,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":0},"sourceEventSeqs":[0],"data":{"turn":1,"step":1,"message":{"role":"tool","id":"r0","content":[{"type":"text","text":"short"}],"source":{"kind":"tool","callId":"c"},"toolCallId":"c","isError":false}}}`)
	result, err := FoldSurface(append(evs(t, base...), same), nil)
	mustOK(t, err)
	if !reflect.DeepEqual(result.Nodes, seqsOf(2, 1)) {
		t.Fatal(result.Nodes)
	}
	spanning := ev(t, `{"type":"tool/result","seq":2,"time":0,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1},"sourceEventSeqs":[0,1],"data":{"turn":1,"step":1,"message":{"role":"tool","id":"r0","content":[],"source":{"kind":"tool","callId":"c"},"toolCallId":"c","isError":false}}}`)
	_, err = FoldSurface(append(evs(t, base...), spanning), nil)
	mustErr(t, err, "tool/result surface replacement must rewrite exactly one current node")
}

func TestSystemHeadProtection(t *testing.T) {
	system := `{"type":"system/message","seq":0,"time":0,"surfaceOp":"append","data":{"turn":0,"step":0,"message":{"role":"system","id":"s","content":[{"type":"text","text":"sys"}],"source":{"kind":"system-prompt"}}}}`
	events := evs(t, system, userEvent(1), `{"type":"user/message","seq":2,"time":0,"data":`+userMsgID("x")+`,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1},"sourceEventSeqs":[0,1]}`)
	_, err := FoldSurface(events, nil)
	mustErr(t, err, "node 0 holds the system prompt")
	s, err := NewSession("sys", evs(t, system), nil, nil, nil)
	mustOK(t, err)
	nodes := s.Surface().SystemNodes()
	if len(nodes) != 1 || nodes[0].IsEmpty {
		t.Fatal(nodes)
	}
	_, err = NewSession("sys", evs(t, `{"type":"system/message","seq":0,"time":0,"surfaceOp":"append","data":{"turn":0,"step":0,"message":{"role":"system","id":"s","content":[],"source":{"kind":"user"}}}}`), nil, nil, nil)
	mustErr(t, err, "message must have system-prompt source")
}

func TestSurfaceManagerWindowAndDelta(t *testing.T) {
	events := evs(t, turnStart(0), userEvent(1), userEvent(2))
	log := events[1:]
	m := NewSurfaceManager(func() []SessionEvent { return log }, 1, nil)
	if !reflect.DeepEqual(m.Nodes(), seqsOf(1, 2)) {
		t.Fatal(m.Nodes())
	}
	next := ev(t, userEvent(3))
	mustOK(t, m.ValidateNext(next))
	log = append(log, next)
	if !reflect.DeepEqual(m.Nodes(), seqsOf(1, 2, 3)) {
		t.Fatal(m.Nodes())
	}
	mustErr(t, m.ValidateNext(ev(t, userEvent(9))), "session event seq 9 is not contiguous; expected 4")
	if m.ReplaceGeneration() != 0 || m.ContentGeneration() != 0 {
		t.Fatal("generations")
	}
}

func TestDerivedMessagesAndCache(t *testing.T) {
	s, err := NewSession("derive", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, s, "u0")
	held, _ := s.DeriveMessages()
	_, err = s.Append(EventAssistantAttempt, AssistantAttemptData{Turn: 1, Step: 1, Stream: []llm.AssistantStreamRecord{}}, nil)
	mustOK(t, err)
	_, err = s.Append(EventAssistantMessage, jv(t, `{"turn":1,"step":1,"stream":[],"message":{"role":"assistant","id":"empty","content":[],"source":{"kind":"model","provider":"p","model":"m"}}}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	appendUser(t, s, "u3")
	messages, _ := s.DeriveMessages()
	if len(held) != 1 || len(messages) != 2 || messages[1].ID != "u3" {
		t.Fatal(held, messages)
	}
	_, err = s.Append(EventUserMessage, jv(t, userMsgID("summary")), &SurfaceIntent{SurfaceOp: ReplaceOp(0, 2), SourceEventSeqs: []SessionSeq{0, 2}})
	mustOK(t, err)
	messages, _ = s.DeriveMessages()
	scratch, err := FoldSurface(s.Events(), nil)
	mustOK(t, err)
	if len(messages) != 2 || messages[0].ID != "summary" || !reflect.DeepEqual(scratch.Nodes, s.Surface().Nodes()) || s.Surface().ReplaceGeneration() != 1 {
		t.Fatal(messages)
	}
	if m, _ := s.DeriveEventMessage(ev(t, turnStart(0))); m != nil {
		t.Fatal("boundary derives no message")
	}
}

func projectionFixture() *SessionMessageProjection {
	return &SessionMessageProjection{
		Type: "test/project",
		Project: func(event SessionEvent, context SessionMessageProjectionContext) (map[SessionSeq]llm.Message, error) {
			text, _ := get(event.Data, "text").(string)
			if text == "reject" {
				return nil, errors.New("rejected decision")
			}
			n, _ := sf.AsNumber(get(event.Data, "seq"))
			seq := SessionSeq(n)
			source := context.Events[int(seq)-int(context.BaseSeq)]
			message := DeriveEventMessage(source, context.Messages)
			changed := *message
			changed.Content = []llm.ContentBlock{llm.TextBlock(text)}
			return map[SessionSeq]llm.Message{seq: changed}, nil
		},
	}
}

func TestMessageProjections(t *testing.T) {
	_, err := FoldSurface(evs(t, `{"type":"image/offload","seq":0,"time":0,"data":{}}`), nil)
	mustErr(t, err, "requires a message projection")
	projection := projectionFixture()
	s, err := NewSession("pure", nil, nil, nil, []*SessionMessageProjection{projection})
	mustOK(t, err)
	source := appendUser(t, s, "u0")
	_, err = s.Append("test/project", map[string]any{"seq": 0, "text": "reject"}, nil)
	mustErr(t, err, "rejected decision")
	_, err = s.Append("test/project", map[string]any{"seq": 0, "text": "projected"}, nil)
	mustOK(t, err)
	messages, _ := s.DeriveMessages()
	if messages[0].Content[0].Text != "projected" || s.Surface().ReplaceGeneration() != 0 || s.Surface().ContentGeneration() != 1 {
		t.Fatal(messages)
	}
	folded, err := FoldSurface(s.Events(), []*SessionMessageProjection{projection})
	mustOK(t, err)
	if DeriveEventMessage(source, folded.ProjectedMessages).Content[0].Text != "projected" || DeriveEventMessage(source, nil).Content[0].Text != "hello u0" {
		t.Fatal("detached fold")
	}
}

func TestMessageProjectionRegistrationByFiber(t *testing.T) {
	root, store := newStore(t)
	projection := projectionFixture()
	var disposer interface{ Dispose() }
	d, err := store.RegisterMessageProjection(root, projection)
	mustOK(t, err)
	disposer = d
	_, err = store.RegisterMessageProjection(root, projection)
	mustErr(t, err, "already registered")
	live, err := store.Create(root, "live", nil)
	mustOK(t, err)
	appendUser(t, live, "u0")
	_, err = live.Append("test/project", map[string]any{"seq": 0, "text": "changed"}, nil)
	mustOK(t, err)
	child, err := store.Fork(root, live, nil, "")
	mustOK(t, err)
	if messages, err := child.DeriveMessages(); err != nil || messages[0].Content[0].Text != "changed" {
		t.Fatal(messages, err)
	}
	disposer.Dispose()
	if len(store.MessageProjections()) != 0 {
		t.Fatal("projection not removed")
	}
	for _, s := range []*Session{live, child} {
		_, err := s.DeriveMessages()
		mustErr(t, err, "was removed or replaced")
		_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
		mustErr(t, err, "was removed or replaced")
	}
}

func TestDeveloperHeaderReferences(t *testing.T) {
	header := `{"type":"request/header","seq":0,"time":0,"data":{"header":{"config":{"provider":"p","model":"m"},"tools":[{"name":"bash","description":"run","parameters":{"type":"object"}}]},"reason":"initial"}}`
	developer := func(seq int, extra string) string {
		return `{"type":"developer/message","seq":` + itoa(seq) + `,"time":0,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"role":"developer","id":"d` + itoa(seq) + `","content":[{"type":"tool-addition","toolName":"bash"}],"source":{"kind":"tool-update"}}` + extra + `}}`
	}
	s, err := NewSession("dev", evs(t, header, developer(1, `,"headerSeq":0`)), nil, nil, nil)
	mustOK(t, err)
	history, err := s.ToolHistory()
	mustOK(t, err)
	if len(history.Updates) != 1 || len(history.Updates[0].Additions) != 1 || history.Updates[0].Additions[0].Name != "bash" {
		t.Fatal(history)
	}
	_, err = NewSession("dev", evs(t, header, developer(1, "")), nil, nil, nil)
	mustErr(t, err, "requires headerSeq exactly when tool additions are present")
	_, err = NewSession("dev", evs(t, `{"type":"request/header","seq":0,"time":0,"data":{"header":{"config":{"provider":"p","model":"m"}},"reason":"initial"}}`, developer(1, `,"headerSeq":0`)), nil, nil, nil)
	mustErr(t, err, `developer/message tool-addition "bash" must name exactly one tool in headerSeq 0`)
	_, err = NewSession("dev", evs(t, turnStart(0), developer(1, `,"headerSeq":0`)), nil, nil, nil)
	mustErr(t, err, "developer/message headerSeq must reference an earlier request/header")
}

func TestSurfaceTypeGuards(t *testing.T) {
	appendEvent := ev(t, userEvent(0))
	replace := ev(t, `{"type":"user/message","seq":1,"time":0,"data":`+userMsgID("x")+`,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":0},"sourceEventSeqs":[0]}`)
	markerless := SessionEvent{Type: EventUserMessage, Data: jv(t, userMsg)}
	if !IsAppendSurfaceEvent(appendEvent) || IsReplacementSurfaceEvent(appendEvent) || !IsReplacementSurfaceEvent(replace) ||
		IsSurfaceEvent(markerless) || IsSurfaceEvent(ev(t, turnStart(0))) || !IsSurfaceEligibleType(EventToolResult) || IsSurfaceEligibleType(EventToolCall) {
		t.Fatal("guards")
	}
	if replace.SurfaceOp == nil || !replace.SurfaceOp.Replace || replace.SurfaceOp.EndSeq != 0 || len(replace.SourceEventSeqs) != 1 {
		t.Fatal("typed decode", replace)
	}
}
