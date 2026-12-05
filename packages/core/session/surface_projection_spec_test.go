// Port of the remaining DSH packages/core/session/tests/developer-header.spec.ts
// and message-projections.spec.ts cases: tool changes bound to their immutable
// historical request header (same batch, compound changes, replacement,
// restore, fork, imported history) and the loaded-window/candidate projection
// edges.

package session

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const (
	searchTool   = `{"name":"search","description":"Search","parameters":{}}`
	secondTool   = `{"name":"search","description":"Second","parameters":{}}`
	otherTool    = `{"name":"other","description":"Other","parameters":{}}`
	renamedTool  = `{"name":"different","description":"Search","parameters":{}}`
	headerConfig = `"config":{"provider":"test","model":"test"}`
)

// requestHeaderData is a request/header payload with the given tool list ("" =
// no tools member).
func requestHeaderData(t testing.TB, reason, tools string) sf.Value {
	t.Helper()
	toolsMember := ""
	if tools != "" {
		toolsMember = `,"tools":[` + tools + `]`
	}
	return jv(t, `{"reason":"`+reason+`","header":{`+headerConfig+toolsMember+`}}`)
}

// openedSession starts a session with one initial header over tools and
// returns it with that header's seq.
func openedSession(t *testing.T, tools string) (*Session, SessionSeq) {
	t.Helper()
	s, err := NewSession("developer-header", nil, nil, nil, nil)
	mustOK(t, err)
	// DSH's `opened()`: a turn and step precede the header, so seq 0 is not a
	// request/header and references below the header are refused.
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	_, err = s.Append(EventStepStart, jv(t, `{"turn":1,"step":1}`), nil)
	mustOK(t, err)
	header, err := s.Append(EventRequestHeader, requestHeaderData(t, "initial", tools), nil)
	mustOK(t, err)
	return s, header.Seq
}

// addition returns a developer message carrying the given tool changes (one
// tool addition for "search" by default).
func addition(t *testing.T, blocks ...llm.ContentBlock) llm.Message {
	t.Helper()
	if len(blocks) == 0 {
		blocks = []llm.ContentBlock{llm.ToolAdditionBlock("search")}
	}
	return llm.CreateDeveloperMessage(blocks, llm.MessageSource{Kind: "test"})
}

// developerAppend appends one developer message bound to headerSeq.
func developerAppend(t *testing.T, s *Session, headerSeq *SessionSeq, message llm.Message) SessionEvent {
	t.Helper()
	event, err := s.Append(EventDeveloperMessage, DeveloperMessageData{Turn: 1, Step: 1, HeaderSeq: headerSeq, Message: message}, &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	return event
}

func TestDeveloperHeaderResolvesAToolAdditionInTheSameBatch(t *testing.T) {
	s, err := NewSession("batch-developer-header", nil, nil, nil, nil)
	mustOK(t, err)
	message := addition(t)
	_, err = s.AppendBatch([]SessionEventInput{
		{Type: EventRequestHeader, Data: requestHeaderData(t, "initial", searchTool)},
		{Type: EventDeveloperMessage, Data: DeveloperMessageData{Turn: 1, Step: 1, HeaderSeq: seqPtr(0), Message: message}, Surface: &SurfaceIntent{SurfaceOp: AppendOp}},
	})
	mustOK(t, err)
	if got := s.Seq(); got != 2 {
		t.Fatalf("seq = %d", got)
	}
	messages, err := s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 1 || !reflect.DeepEqual(messages[0].Content, message.Content) {
		t.Fatalf("messages = %+v", messages)
	}
	folded, err := FoldSurface(s.Events(), nil)
	mustOK(t, err)
	if !reflect.DeepEqual(folded.Nodes, []SessionSeq{1}) {
		t.Fatalf("nodes = %v", folded.Nodes)
	}
}

func TestDeveloperHeaderRejectsANonEarlierBatchHeaderReference(t *testing.T) {
	for _, reference := range []int{1, 2} {
		s, err := NewSession("invalid-batch-developer-header", nil, nil, nil, nil)
		mustOK(t, err)
		_, err = s.AppendBatch([]SessionEventInput{
			{Type: EventRequestHeader, Data: requestHeaderData(t, "initial", searchTool)},
			{Type: EventDeveloperMessage, Data: DeveloperMessageData{Turn: 1, Step: 1, HeaderSeq: seqPtr(reference), Message: addition(t)}, Surface: &SurfaceIntent{SurfaceOp: AppendOp}},
		})
		mustErr(t, err, "earlier request/header")
		if got := s.Seq(); got != 0 {
			t.Fatalf("reference %d committed a prefix: seq = %d", reference, got)
		}
		if nodes := s.Surface().Nodes(); len(nodes) != 0 {
			t.Fatalf("reference %d committed nodes %v", reference, nodes)
		}
	}
}

func TestDeveloperHeaderKeepsAnOlderBindingThroughCompoundChanges(t *testing.T) {
	s, headerSeq := openedSession(t, searchTool+","+otherTool)
	_, err := s.Append(EventRequestHeader, requestHeaderData(t, "change", secondTool), nil)
	mustOK(t, err)
	initial := developerAppend(t, s, seqPtr(int(headerSeq)), addition(t,
		llm.ToolRemovalBlock("search"),
		llm.ToolAdditionBlock("search"),
		llm.ToolAdditionBlock("other"),
	))
	replacement, err := s.Append(EventDeveloperMessage, DeveloperMessageData{
		Turn: 1, Step: 1, HeaderSeq: seqPtr(int(headerSeq)), Message: addition(t),
	}, &SurfaceIntent{SurfaceOp: ReplaceOp(initial.Seq, initial.Seq), SourceEventSeqs: []SessionSeq{initial.Seq}})
	mustOK(t, err)
	events := s.Events()
	// The historical header keeps the tool list the addition bound to.
	tools, _ := isArray(get(get(events[int(headerSeq)].Data, "header"), "tools"))
	if len(tools) != 2 || get(tools[1], "name") != "other" {
		t.Fatalf("historical tools = %v", tools)
	}
	replacementData, err := DecodeData[DeveloperMessageData](replacement)
	mustOK(t, err)
	if content := replacementData.Message.Content; len(content) != 1 || content[0].ToolName != "search" {
		t.Fatalf("replacement content = %+v", content)
	}
	folded, err := FoldSurface(events, nil)
	mustOK(t, err)
	if !reflect.DeepEqual(folded.Nodes, []SessionSeq{replacement.Seq}) {
		t.Fatalf("nodes = %v", folded.Nodes)
	}
	restored, err := RestoreSession(s.ID(), events, s.Header(), 0, SeedSharedFrozen, nil)
	mustOK(t, err)
	restoredMessages, err := restored.DeriveMessages()
	mustOK(t, err)
	if len(restoredMessages) != 1 || restoredMessages[0].Content[0].ToolName != "search" {
		t.Fatalf("restored messages = %+v", restoredMessages)
	}
	childHeader := s.Header()
	childHeader.ID = "developer-header-child"
	childHeader.ParentSession = s.ID()
	childHeader.IsSeeded = true
	child, err := NewSession(childHeader.ID, BuildForkSeed(events, replacement.Seq), &childHeader, offset(int(replacement.Seq)+1), nil)
	mustOK(t, err)
	childEvents := child.Events()
	if got := childEvents[int(replacement.Seq)]; sf.Stringify(got.Data) != sf.Stringify(replacement.Data) || got.Type != replacement.Type {
		t.Fatalf("forked replacement = %+v", got)
	}
	if got := childEvents[int(headerSeq)]; sf.Stringify(got.Data) != sf.Stringify(events[int(headerSeq)].Data) {
		t.Fatalf("forked header = %s", sf.Stringify(got.Data))
	}
}

func TestDeveloperHeaderRejectsANonHeaderOrNonEarlierReference(t *testing.T) {
	for _, reference := range []int{0, 3, 100} {
		s, _ := openedSession(t, searchTool)
		before := len(s.Events())
		_, err := s.Append(EventDeveloperMessage, DeveloperMessageData{
			Turn: 1, Step: 1, HeaderSeq: seqPtr(reference), Message: addition(t),
		}, &SurfaceIntent{SurfaceOp: AppendOp})
		mustErr(t, err, "earlier request/header")
		if after := len(s.Events()); after != before {
			t.Fatalf("reference %d appended %d events", reference, after-before)
		}
	}
}

func TestDeveloperHeaderRefusesMissingOrAmbiguousHistoricalToolNames(t *testing.T) {
	for _, tools := range []string{
		renamedTool,
		searchTool + "," + searchTool,
	} {
		s, headerSeq := openedSession(t, tools)
		_, err := s.Append(EventDeveloperMessage, DeveloperMessageData{
			Turn: 1, Step: 1, HeaderSeq: seqPtr(int(headerSeq)), Message: addition(t),
		}, &SurfaceIntent{SurfaceOp: AppendOp})
		mustErr(t, err, "exactly one tool")
	}
}

func TestDeveloperHeaderRejectsInlineDefinitionsAndUnnamedTools(t *testing.T) {
	s, headerSeq := openedSession(t, searchTool)
	inline := jv(t, `{"turn":1,"step":1,"headerSeq":`+itoa(int(headerSeq))+`,"message":{"role":"developer","id":"d1","content":[{"type":"tool-addition","toolName":"search","tool":{"name":"search","description":"","parameters":{}}}],"source":{"kind":"test"}}}`)
	_, err := s.Append(EventDeveloperMessage, inline, &SurfaceIntent{SurfaceOp: AppendOp})
	mustErr(t, err, "omit inline tool definitions")
	unnamed := jv(t, `{"turn":1,"step":1,"headerSeq":`+itoa(int(headerSeq))+`,"message":{"role":"developer","id":"d2","content":[{"type":"tool-addition","toolName":""}],"source":{"kind":"test"}}}`)
	_, err = s.Append(EventDeveloperMessage, unnamed, &SurfaceIntent{SurfaceOp: AppendOp})
	mustErr(t, err, "nonempty toolName")
}

func TestDeveloperHeaderRefusesAnIncompleteReferencedDefinition(t *testing.T) {
	for _, tools := range []string{
		`{"name":"search"}`,
		`{"name":"search","description":null,"parameters":{}}`,
		`{"name":"search","description":"","parameters":[]}`,
		`{"name":"search","description":"","parameters":{},"deferLoading":false}`,
	} {
		header := `{"type":"request/header","seq":0,"time":4,"data":{"reason":"initial","header":{` + headerConfig + `,"tools":[` + tools + `]}}}`
		developer := `{"type":"developer/message","seq":1,"time":4,"surfaceOp":"append","data":{"turn":1,"step":1,"headerSeq":0,"message":{"role":"developer","id":"d1","content":[{"type":"tool-addition","toolName":"search"}],"source":{"kind":"test"}}}}`
		_, err := NewSession("incomplete-tool", evs(t, header, developer), nil, nil, nil)
		if err == nil {
			t.Fatalf("%s must be refused", tools)
		}
		if !strings.Contains(err.Error(), "complete tool definition") && !strings.Contains(err.Error(), "deferLoading") {
			t.Fatalf("%s: %v", tools, err)
		}
	}
}

func TestDeveloperHeaderAppliesTheBindingCheckToImportedEventsAndFolds(t *testing.T) {
	s, _ := openedSession(t, searchTool)
	invalid := ev(t, `{"type":"developer/message","seq":1,"time":4,"surfaceOp":"append","data":{"turn":1,"step":1,"headerSeq":0,"message":{"role":"developer","id":"d1","content":[{"type":"tool-addition","toolName":"search"}],"source":{"kind":"test"}}}}`)
	// The imported reference points at seq 0 of a header-only log that does not
	// carry the tool: rejected both when a Session adopts it and when the
	// surface is folded over the same log.
	events := []SessionEvent{ev(t, `{"type":"request/header","seq":0,"time":1,"data":{"reason":"initial","header":{`+headerConfig+`,"tools":[`+renamedTool+`]}}}`), invalid}
	_, err := NewSession("bad-import", events, nil, nil, nil)
	mustErr(t, err, "exactly one tool")
	_, err = FoldSurface(events, nil)
	mustErr(t, err, "exactly one tool")
	// A reference that is not a request header at all is refused as non-earlier.
	notAHeader := []SessionEvent{ev(t, turnStart(0)), invalid}
	_, err = NewSession("bad-import-header", notAHeader, nil, nil, nil)
	mustErr(t, err, "earlier request/header")
	_, err = FoldSurface(notAHeader, nil)
	mustErr(t, err, "earlier request/header")
	_ = s
}

func TestMessageProjectionsAppliesASuppliedInterpreterToALoadedWindow(t *testing.T) {
	projection := projectionFixture()
	s, err := NewSession("window", nil, nil, nil, []*SessionMessageProjection{projection})
	mustOK(t, err)
	appendUser(t, s, "u0")
	source := appendUser(t, s, "u1")
	_, err = s.Append("test/project", map[string]any{"seq": int(source.Seq), "text": "window"}, nil)
	mustOK(t, err)
	window := s.Events()[1:]
	surface := NewSurfaceManager(func() []SessionEvent { return window }, 1, func() []*SessionMessageProjection {
		return []*SessionMessageProjection{projection}
	})
	if nodes := surface.Nodes(); !reflect.DeepEqual(nodes, []SessionSeq{source.Seq}) {
		t.Fatalf("nodes = %v", nodes)
	}
	message, err := surface.DeriveEventMessage(source)
	mustOK(t, err)
	if message == nil || len(message.Content) != 1 || message.Content[0].Text != "window" {
		t.Fatalf("derived = %+v", message)
	}
}

func TestMessageProjectionsDoesNotRetainAnInterpreterForAnUncommittedCandidate(t *testing.T) {
	projection := projectionFixture()
	s, err := NewSession("candidate", nil, nil, nil, nil)
	mustOK(t, err)
	source := appendUser(t, s, "u0")
	definitions := []*SessionMessageProjection{projection}
	surface := NewSurfaceManager(func() []SessionEvent { return s.Events() }, 0, func() []*SessionMessageProjection {
		return definitions
	})
	mustOK(t, surface.ValidateNext(ev(t, `{"type":"test/project","seq":1,"time":0,"data":{"seq":`+itoa(int(source.Seq))+`,"text":"unused"}}`)))
	definitions = nil
	message, err := surface.DeriveEventMessage(source)
	mustOK(t, err)
	if message == nil || message.Content[0].Text != "hello u0" {
		t.Fatalf("derive retained the unused interpreter: %+v", message)
	}
}
