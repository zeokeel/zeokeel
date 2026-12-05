// Port of the remaining cases of DSH packages/core/session/tests/surface.spec.ts
// (windowed folds at a nonzero base offset, negative-zero sequences, atomic
// candidate validation, snapshot isolation, system/developer nodes, surface
// generations). Every test names the DSH case it translates.

package session

import (
	"reflect"
	"strings"
	"testing"
)

// userText is a user/message envelope literal with arbitrary text and source kind.
func userText(seq int, id, text, kind string, surface string) string {
	out := `{"type":"user/message","seq":` + itoa(seq) + `,"time":0,`
	if surface != "" {
		out += `"surfaceOp":` + surface + `,`
	}
	return out + `"data":{"role":"user","id":"` + id + `","content":[{"type":"text","text":"` + text + `"}],"source":{"kind":"` + kind + `"}}}`
}

// systemText is a system/message envelope with the given surface metadata.
func systemText(seq int, text, surface, extra string, sources ...int) string {
	content := `[{"type":"text","text":"` + text + `"}]`
	if text == "" {
		content = `[]`
	}
	cited := ""
	if len(sources) > 0 {
		listed := make([]string, len(sources))
		for i, source := range sources {
			listed[i] = itoa(source)
		}
		cited = `,"sourceEventSeqs":[` + strings.Join(listed, ",") + `]`
	}
	return `{"type":"system/message","seq":` + itoa(seq) + `,"time":0,"surfaceOp":` + surface + cited + `,"data":{"turn":1,"step":1,"message":{"role":"system","id":"s` + itoa(seq) + `","content":` + content + `,"source":{"kind":"system-prompt"` + extra + `}}}}`
}

// TestSurfaceManagerWindowOffset ports DSH "folds a contiguous window without
// materializing earlier event sequences", "validates tool-result rewrites
// against a nonzero window offset" and "rejects a replacement that crosses a
// loaded window head" (surface.spec.ts, SurfaceManager).
func TestSurfaceManagerWindowOffset(t *testing.T) {
	const base = 400000
	log := evs(t, userEvent(base), userEvent(base+1),
		`{"type":"user/message","seq":`+itoa(base+2)+`,"time":0,"surfaceOp":{"op":"replace","startSeq":`+itoa(base)+`,"endSeq":`+itoa(base)+`},"sourceEventSeqs":[`+itoa(base)+`],"data":`+userMsgID("summary")+"}")
	m := NewSurfaceManager(func() []SessionEvent { return log }, SessionLogOffset(base), nil)
	if !reflect.DeepEqual(m.Nodes(), seqsOf(base+2, base+1)) || m.ReplaceGeneration() != 1 {
		t.Fatal(m.Nodes(), m.ReplaceGeneration())
	}

	// A tool-result rewrite is validated against the same nonzero window.
	// Both envelopes carry the same identified message, so only the content
	// comparison decides.
	resultMessage := `{"role":"tool","id":"r0","content":[{"type":"text","text":"result"}],"source":{"kind":"tool","callId":"call"},"toolCallId":"call","isError":false}`
	original := `{"type":"tool/result","seq":` + itoa(base) + `,"time":0,"surfaceOp":"append","data":{"turn":1,"step":1,"message":` + resultMessage + `}}`
	rewrite := `{"type":"tool/result","seq":` + itoa(base+1) + `,"time":0,"surfaceOp":{"op":"replace","startSeq":` + itoa(base) + `,"endSeq":` + itoa(base) + `},"sourceEventSeqs":[` + itoa(base) + `],"data":{"turn":1,"step":1,"message":` + resultMessage + `}}`
	toolLog := evs(t, original, rewrite)
	tool := NewSurfaceManager(func() []SessionEvent { return toolLog }, SessionLogOffset(base), nil)
	if !reflect.DeepEqual(tool.Nodes(), seqsOf(base+1)) {
		t.Fatal(tool.Nodes())
	}

	// A replacement may not reach below the loaded window head.
	crossing := evs(t, userEvent(base),
		`{"type":"user/message","seq":`+itoa(base+1)+`,"time":0,"surfaceOp":{"op":"replace","startSeq":`+itoa(base-1)+`,"endSeq":`+itoa(base)+`},"sourceEventSeqs":[`+itoa(base-1)+`,`+itoa(base)+`],"data":`+userMsgID("x")+"}")
	window := NewSurfaceManager(func() []SessionEvent { return crossing }, SessionLogOffset(base), nil)
	mustErr(t, window.catchUp(), "surface replace: start seq 399999 not found in surface")
}

// TestSurfaceFoldResultIsolation ports DSH "shares ordered entries and nested
// replacement ranges with foldSurface" and "does not retain fold-only
// replacement history in incremental state".
func TestSurfaceFoldResultIsolation(t *testing.T) {
	s, err := NewSession("shared-fold", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, s, "a")
	appendUser(t, s, "b")
	_, err = s.Append(EventUserMessage, jv(t, userMsgID("summary")), &SurfaceIntent{SurfaceOp: ReplaceOp(0, 0), SourceEventSeqs: []SessionSeq{0}})
	mustOK(t, err)
	_, err = s.Append(EventUserMessage, jv(t, userMsgID("summary 2")), &SurfaceIntent{SurfaceOp: ReplaceOp(2, 1), SourceEventSeqs: []SessionSeq{2, 1}})
	mustOK(t, err)

	folded, err := FoldSurface(s.Events(), nil)
	mustOK(t, err)
	if !reflect.DeepEqual(folded.Nodes, s.Surface().Nodes()) {
		t.Fatal(folded.Nodes, s.Surface().Nodes())
	}
	want := []SurfaceFoldReplacement{
		{Seq: 2, Start: 0, End: 0, ShadowedSeqs: seqsOf(0)},
		{Seq: 3, Start: 2, End: 1, ShadowedSeqs: seqsOf(2, 1)},
	}
	if !reflect.DeepEqual(folded.Replacements, want) {
		t.Fatal(folded.Replacements)
	}
	// Mutating the fold result must not reach the live surface or a later fold.
	folded.Nodes[0] = 99
	folded.Replacements[0].ShadowedSeqs = append(folded.Replacements[0].ShadowedSeqs, 99)
	if !reflect.DeepEqual(s.Surface().Nodes(), seqsOf(3)) {
		t.Fatal(s.Surface().Nodes())
	}
	again, err := FoldSurface(s.Events(), nil)
	mustOK(t, err)
	if !reflect.DeepEqual(again.Nodes, seqsOf(3)) || !reflect.DeepEqual(again.Replacements[0].ShadowedSeqs, seqsOf(0)) {
		t.Fatal(again)
	}
	// The incremental state keeps no replacement history: only replacements
	// observed while replaying a whole log carry it.
	state := reflect.TypeOf(surfaceFoldState{})
	if _, ok := state.FieldByName("replacements"); ok {
		t.Fatal("incremental surface state retains fold-only replacement history")
	}
}

// TestSurfaceFoldMarkerRules ports DSH "foldSurface rejects a surface-eligible
// event without its mandatory marker", "foldSurface rejects surfaceOp on a
// non-surface event", "rejects obsolete Assistant chunk references on an
// assistant message" and the sourceEventSeqs shape rejections of
// "rejects %s".
func TestSurfaceFoldMarkerRules(t *testing.T) {
	// A surface-eligible type without its marker never entered the surface.
	_, err := FoldSurface(evs(t, userText(0, "u0", "hidden", "user", "")), nil)
	mustErr(t, err, `session event "user/message" is surface-eligible and requires a surfaceOp marker`)
	// A log-only event cannot carry a surface operation.
	_, err = FoldSurface(evs(t, `{"type":"turn/start","seq":0,"time":0,"data":{"turn":1},"surfaceOp":"append"}`), nil)
	mustErr(t, err, `session event "turn/start" is not surface-eligible and cannot carry surfaceOp`)
	// An assistant message embeds its source stream.
	_, err = FoldSurface(evs(t, `{"type":"assistant/message","seq":0,"time":0,"surfaceOp":"append","sourceEventSeqs":[],"data":{"turn":1,"step":1,"stream":[],"message":`+assistantMsg+`}}`), nil)
	mustErr(t, err, "assistant/message embeds its source stream and cannot carry sourceEventSeqs")

	for _, c := range []struct{ name, sources, want string }{
		{"a non-array", `"invalid"`, "sourceEventSeqs on event at seq 0 must be an array when present"},
		{"an empty array", `[]`, "sourceEventSeqs must not be empty"},
		{"a non-number", `["0"]`, `sourceEventSeqs must densely contain non-negative safe integers`},
		{"a fractional number", `[0.5]`, "densely contain non-negative safe integers"},
		{"a negative number", `[-1]`, "densely contain non-negative safe integers"},
		{"a self reference", `[0]`, "sourceEventSeqs must reference earlier events"},
	} {
		events := evs(t, `{"type":"user/message","seq":0,"time":0,"surfaceOp":"append","sourceEventSeqs":`+c.sources+`,"data":`+userMsgID("u0")+`}`)
		_, err := FoldSurface(events, nil)
		if err == nil {
			t.Fatalf("%s: expected an error", c.name)
		}
		mustErr(t, err, c.want)
	}
	// A sparse array (JSON null hole) is not a dense sequence list.
	_, err = FoldSurface(evs(t, `{"type":"user/message","seq":0,"time":0,"surfaceOp":"append","sourceEventSeqs":[null],"data":`+userMsgID("u0")+`}`), nil)
	mustErr(t, err, "densely contain non-negative safe integers")
	// Duplicates are refused.
	_, err = FoldSurface(evs(t, userEvent(0),
		`{"type":"user/message","seq":1,"time":0,"surfaceOp":"append","sourceEventSeqs":[0,0],"data":`+userMsgID("u1")+`}`), nil)
	mustErr(t, err, "sourceEventSeqs must not contain duplicates")
	// A non-contiguous log is refused at the next boundary.
	_, err = FoldSurface(evs(t, userEvent(0), `{"type":"user/message","seq":2,"time":0,"surfaceOp":"append","sourceEventSeqs":[1],"data":`+userMsgID("u2")+`}`), nil)
	mustErr(t, err, "seq 2 is not contiguous; expected 1")
}

// TestSurfaceFoldAtomicCandidateValidation ports DSH "leaves incremental
// state unchanged when candidate validation fails": a refused append leaves
// the log, the surface identity and both generations untouched.
func TestSurfaceFoldAtomicCandidateValidation(t *testing.T) {
	s, err := NewSession("atomic-validation", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, s, "a")
	surface := s.Surface()
	nodes := surface.Nodes()
	if !reflect.DeepEqual(nodes, seqsOf(0)) || surface.ReplaceGeneration() != 0 {
		t.Fatal(nodes)
	}
	// A replacement must cite the shadowed node it rewrites.
	_, err = s.Append(EventAssistantMessage, jv(t, `{"turn":1,"step":1,"stream":[],"message":`+assistantMsg+`}`), &SurfaceIntent{SurfaceOp: ReplaceOp(0, 0)})
	mustErr(t, err, "missing 0")
	if len(s.Events()) != 1 || !reflect.DeepEqual(s.Surface().Nodes(), seqsOf(0)) || s.Surface().ReplaceGeneration() != 0 {
		t.Fatal("refused append changed the session", s.Events())
	}
	appendUser(t, s, "b")
	if !reflect.DeepEqual(s.Surface().Nodes(), seqsOf(0, 1)) || s.Surface().ReplaceGeneration() != 0 {
		t.Fatal(s.Surface().Nodes())
	}
	folded, err := FoldSurface(s.Events(), nil)
	mustOK(t, err)
	if !reflect.DeepEqual(folded.Nodes, s.Surface().Nodes()) {
		t.Fatal("fold disagrees after a refused candidate")
	}
}

// TestSurfaceFoldSequenceListAndReplay ports DSH "folds an ordered sequence
// list from surfaceOp: append markers", "empty surface yields empty nodes",
// "picks up new events incrementally (delta processing)" and "replays
// identically from a seeded log with surface markers".
func TestSurfaceFoldSequenceListAndReplay(t *testing.T) {
	s, err := NewSession("ss", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	appendUser(t, s, "hello")
	_, err = s.Append(EventAssistantMessage, jv(t, `{"turn":1,"step":1,"stream":[],"message":`+assistantMsg+`}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	_, err = s.Append(EventTurnEnd, jv(t, `{"turn":1,"reason":{"kind":"completed"}}`), nil)
	mustOK(t, err)
	if !reflect.DeepEqual(s.Surface().Nodes(), seqsOf(1, 2)) {
		t.Fatal(s.Surface().Nodes())
	}
	// Delta processing picks up the next surface event after the boundary.
	_, err = s.Append(EventToolResult, jv(t, `{"turn":1,"step":1,"message":{"role":"tool","id":"r4","content":[{"type":"text","text":"ok"}],"source":{"kind":"tool","callId":"c1"},"toolCallId":"c1","isError":false}}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	if !reflect.DeepEqual(s.Surface().Nodes(), seqsOf(1, 2, 4)) {
		t.Fatal(s.Surface().Nodes())
	}
	replayed, err := NewSession("replay", s.Events(), nil, nil, nil)
	mustOK(t, err)
	if !reflect.DeepEqual(replayed.Surface().Nodes(), seqsOf(1, 2, 4)) {
		t.Fatal(replayed.Surface().Nodes())
	}
	original, err := s.DeriveMessages()
	mustOK(t, err)
	restored, err := replayed.DeriveMessages()
	mustOK(t, err)
	if !reflect.DeepEqual(original, restored) {
		t.Fatal(original, restored)
	}

	empty, err := NewSession("empty", nil, nil, nil, nil)
	mustOK(t, err)
	for _, input := range []SessionEventInput{
		{Type: EventTurnStart, Data: TurnStartData{Turn: 1}},
		{Type: EventStepStart, Data: jv(t, `{"turn":1,"step":1}`)},
		{Type: EventStepEnd, Data: jv(t, `{"turn":1,"step":1}`)},
		{Type: EventTurnEnd, Data: jv(t, `{"turn":1,"reason":{"kind":"completed"}}`)},
	} {
		_, err := empty.Append(input.Type, input.Data, nil)
		mustOK(t, err)
	}
	if len(empty.Surface().Nodes()) != 0 {
		t.Fatal(empty.Surface().Nodes())
	}
	if messages, err := empty.DeriveMessages(); err != nil || len(messages) != 0 {
		t.Fatal(messages, err)
	}
}

// TestSurfaceFoldReplaceSplices ports DSH "rebuild with replace operation
// splices out shadowed nodes", "replace with both ends at real nodes splices
// only the range", "single-node replacement (start === end)" and "replace
// starting at non-head position preserves surrounding order".
func TestSurfaceFoldReplaceSplices(t *testing.T) {
	// Shadow head and middle, keep the tail.
	s, err := NewSession("splice", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, s, "a")
	appendUser(t, s, "b")
	appendUser(t, s, "c")
	_, err = s.Append(EventUserMessage, jv(t, userMsgID("summary")), &SurfaceIntent{SurfaceOp: ReplaceOp(0, 1), SourceEventSeqs: []SessionSeq{0, 1}})
	mustOK(t, err)
	if !reflect.DeepEqual(s.Surface().Nodes(), seqsOf(3, 2)) {
		t.Fatal(s.Surface().Nodes())
	}
	// A single-node replacement keeps both neighbours.
	single, err := NewSession("single", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, single, "a")
	appendUser(t, single, "b")
	_, err = single.Append(EventUserMessage, jv(t, userMsgID("x")), &SurfaceIntent{SurfaceOp: ReplaceOp(1, 1), SourceEventSeqs: []SessionSeq{1}})
	mustOK(t, err)
	if !reflect.DeepEqual(single.Surface().Nodes(), seqsOf(0, 2)) {
		t.Fatal(single.Surface().Nodes())
	}
	// Replacing a middle node preserves the surrounding order.
	middle, err := NewSession("mid-replace", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, middle, "a")
	appendUser(t, middle, "b")
	appendUser(t, middle, "c")
	_, err = middle.Append(EventUserMessage, jv(t, userMsgID("x")), &SurfaceIntent{SurfaceOp: ReplaceOp(1, 1), SourceEventSeqs: []SessionSeq{1}})
	mustOK(t, err)
	if !reflect.DeepEqual(middle.Surface().Nodes(), seqsOf(0, 3, 2)) {
		t.Fatal(middle.Surface().Nodes())
	}
	// A replacement inside a seeded surface replays identically.
	seeded, err := NewSession("sampled", middle.Events(), nil, nil, nil)
	mustOK(t, err)
	if !reflect.DeepEqual(seeded.Surface().Nodes(), middle.Surface().Nodes()) {
		t.Fatal(seeded.Surface().Nodes())
	}
}

// TestSurfaceFoldReplaceRangeErrors ports DSH "throws when replace start is
// not found", "throws when replace end is not found" and "throws when start is
// after end".
func TestSurfaceFoldReplaceRangeErrors(t *testing.T) {
	base := evs(t, userEvent(0), turnStart(1))
	_, err := FoldSurface(append(base, ev(t, `{"type":"user/message","seq":2,"time":0,"surfaceOp":{"op":"replace","startSeq":1,"endSeq":0},"sourceEventSeqs":[0],"data":`+userMsgID("y")+"}")), nil)
	mustErr(t, err, "surface replace: start seq 1 not found")

	base = evs(t, userEvent(0), turnStart(1))
	_, err = FoldSurface(append(base, ev(t, `{"type":"user/message","seq":2,"time":0,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1},"sourceEventSeqs":[0],"data":`+userMsgID("y")+"}")), nil)
	mustErr(t, err, "surface replace: end seq 1 not found")

	reversed := evs(t, userEvent(0), userEvent(1),
		`{"type":"user/message","seq":2,"time":0,"surfaceOp":{"op":"replace","startSeq":1,"endSeq":0},"sourceEventSeqs":[1,0],"data":`+userMsgID("y")+"}")
	for _, log := range [][]SessionEvent{reversed} {
		_, err := FoldSurface(log, nil)
		mustErr(t, err, "is after end seq 0")
	}
	// A session refuses the same invalid range instead of folding it.
	s, err := NewSession("reversed", evs(t, userEvent(0), userEvent(1)), nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventUserMessage, jv(t, userMsgID("y")), &SurfaceIntent{SurfaceOp: ReplaceOp(1, 0), SourceEventSeqs: []SessionSeq{1, 0}})
	mustErr(t, err, "is after end seq 0")
}

// TestSurfaceAppendSnapshotsInputs ports DSH "sourceEventSeqs is snapshot so
// caller mutation does not affect logged event" and "surfaceOp replace object
// is snapshot so caller mutation is isolated".
func TestSurfaceAppendSnapshotsInputs(t *testing.T) {
	s, err := NewSession("immutable", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, s, "source")
	sources := []SessionSeq{0}
	intent := &SurfaceIntent{SurfaceOp: ReplaceOp(0, 0), SourceEventSeqs: sources}
	_, err = s.Append(EventUserMessage, jv(t, userMsgID("h")), intent)
	mustOK(t, err)
	// Mutating the caller's slice and intent after the append is isolated.
	sources[0] = 99
	intent.SurfaceOp.StartSeq = 99
	logged := s.Events()[1]
	if !reflect.DeepEqual(logged.SourceEventSeqs, seqsOf(0)) || logged.SurfaceOp == nil || logged.SurfaceOp.StartSeq != 0 || logged.SurfaceOp.EndSeq != 0 {
		t.Fatal(logged.SourceEventSeqs, logged.SurfaceOp)
	}
	// A recorded append origin is a primitive, not a copied object.
	primitive, err := NewSession("prim", nil, nil, nil, nil)
	mustOK(t, err)
	event, err := primitive.Append(EventAssistantMessage, jv(t, `{"turn":1,"step":1,"stream":[],"message":`+assistantMsg+`}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	if event.surfaceOpValue() != "append" || !IsAppendSurfaceEvent(event) {
		t.Fatal(event.SurfaceOp)
	}
}

// TestSurfaceDeriveMessagePaths ports DSH "uses the surface path when surface
// markers are present", "surface path skips non-surface events (attempts,
// boundaries)", "deriveMessages via surface respects replace", "injected-context
// and user messages appear on surface", "records sourceEventSeqs and surfaceOp
// on a source-derived event", "a non-surface event carries no surface fields"
// and "deriveMessages skips a surface node that derives to null".
func TestSurfaceDeriveMessagePaths(t *testing.T) {
	s, err := NewSession("ctx", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	_, err = s.Append(EventAssistantAttempt, AssistantAttemptData{Turn: 1, Step: 1}, nil)
	mustOK(t, err)
	// An injected context message (watcher source) is a surface node too.
	_, err = s.Append(EventUserMessage, jv(t, `{"role":"user","id":"w0","content":[{"type":"text","text":"file changed"}],"source":{"kind":"watcher"}}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	_, err = s.Append(EventUserMessage, jv(t, `{"role":"user","id":"u2","content":[{"type":"text","text":"focus"}],"source":{"kind":"user"}}`), &SurfaceIntent{SurfaceOp: AppendOp, SourceEventSeqs: []SessionSeq{0, 1}})
	mustOK(t, err)
	_, err = s.Append(EventAssistantMessage, jv(t, `{"turn":1,"step":1,"stream":[],"message":`+assistantMsg+`}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	_, err = s.Append(EventTurnEnd, jv(t, `{"turn":1,"reason":{"kind":"completed"}}`), nil)
	mustOK(t, err)
	messages, err := s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 3 || messages[0].Content[0].Text != "file changed" || messages[1].Content[0].Text != "focus" || messages[2].Role != "assistant" {
		t.Fatal(messages)
	}
	// The source-derived event records both markers on the logged envelope.
	logged := s.Events()[3]
	if !reflect.DeepEqual(logged.SourceEventSeqs, seqsOf(0, 1)) || logged.surfaceOpValue() != "append" {
		t.Fatal(logged.SourceEventSeqs, logged.SurfaceOp)
	}
	// A log-only event carries neither surface field.
	boundary := s.Events()[0]
	if boundary.SurfaceOp != nil || boundary.SourceEventSeqs != nil {
		t.Fatal(boundary.SurfaceOp, boundary.SourceEventSeqs)
	}

	// A folded replacement excludes the shadowed node.
	compacted, err := NewSession("compacted", nil, nil, nil, nil)
	mustOK(t, err)
	appendUser(t, compacted, "original")
	_, err = compacted.Append(EventUserMessage, jv(t, `{"role":"user","id":"compacted","content":[{"type":"text","text":"compacted"}],"source":{"kind":"user"}}`), &SurfaceIntent{SurfaceOp: ReplaceOp(0, 0), SourceEventSeqs: []SessionSeq{0}})
	mustOK(t, err)
	replaced, err := compacted.DeriveMessages()
	mustOK(t, err)
	if len(replaced) != 1 || replaced[0].Content[0].Text != "compacted" {
		t.Fatal(replaced)
	}

	// An empty assistant message is on the surface yet derives no message.
	seed := evs(t, turnStart(0),
		`{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`,
		`{"type":"assistant/message","seq":2,"time":3,"surfaceOp":"append","data":{"turn":1,"step":1,"stream":[],"message":{"role":"assistant","id":"a2","content":[],"source":{"kind":"model","provider":"mock","model":"mock"}}}}`,
		`{"type":"step/end","seq":3,"time":4,"data":{"turn":1,"step":1}}`,
		`{"type":"turn/end","seq":4,"time":5,"data":{"turn":1,"reason":{"kind":"completed"}}}`)
	nomessage, err := NewSession("nomessage", seed, nil, nil, nil)
	mustOK(t, err)
	if messages, err := nomessage.DeriveMessages(); err != nil || len(messages) != 0 {
		t.Fatal(messages, err)
	}
}

// TestSurfaceSystemNodes ports DSH "projects a system node as the leading
// system-role message and an empty one as no message", "replaces node 0 with a
// new system node and rejects other rewrites of the head", "leaves later
// system nodes and a non-system head unprotected", "orders system nodes by
// position and keeps them isolated until a batch commits" and "rejects a
// seeded system/message with a non-system role or non-system-prompt source".
func TestSurfaceSystemNodes(t *testing.T) {
	s, err := NewSession("sys", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	_, err = s.Append(EventSystemMessage, jv(t, `{"turn":1,"step":1,"message":{"role":"system","id":"s0","content":[{"type":"text","text":"be brief"}],"source":{"kind":"system-prompt"}}}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	appendUser(t, s, "hi")
	messages, err := s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 2 || messages[0].Role != "system" || messages[0].Content[0].Text != "be brief" {
		t.Fatal(messages)
	}
	// Replacing the head with an empty system node removes its message.
	head := s.Surface().Nodes()[0]
	_, err = s.Append(EventSystemMessage, jv(t, `{"turn":1,"step":1,"message":{"role":"system","id":"s1","content":[],"source":{"kind":"system-prompt"}}}`), &SurfaceIntent{SurfaceOp: ReplaceOp(head, head), SourceEventSeqs: []SessionSeq{head}})
	mustOK(t, err)
	messages, err = s.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 1 || messages[0].Role != "user" || len(s.Surface().Nodes()) != 2 {
		t.Fatal(messages, s.Surface().Nodes())
	}

	// A new system node may replace node 0; any other type over it is refused.
	replaced, err := FoldSurface(evs(t, systemText(0, "v1", `"append"`, ``), userEvent(1), systemText(2, "v2", `{"op":"replace","startSeq":0,"endSeq":0}`, ``, 0)), nil)
	mustOK(t, err)
	if !reflect.DeepEqual(replaced.Nodes, seqsOf(2, 1)) {
		t.Fatal(replaced.Nodes)
	}
	_, err = FoldSurface(evs(t, systemText(0, "v1", `"append"`, ``), userEvent(1),
		`{"type":"user/message","seq":2,"time":0,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1},"sourceEventSeqs":[0,1],"data":`+userMsgID("u2")+"}"), nil)
	mustErr(t, err, "node 0 holds the system prompt")
	_, err = FoldSurface(evs(t, systemText(0, "v1", `"append"`, ``), userEvent(1),
		systemText(2, "v2", `{"op":"replace","startSeq":0,"endSeq":1}`, ``, 0, 1)), nil)
	mustErr(t, err, "node 0 holds the system prompt")

	// Later system nodes and a non-system head stay unprotected.
	later, err := FoldSurface(evs(t, systemText(0, "v1", `"append"`, ``), userEvent(1), systemText(2, "v2", `"append"`, ``), userEvent(3),
		`{"type":"user/message","seq":4,"time":0,"surfaceOp":{"op":"replace","startSeq":1,"endSeq":3},"sourceEventSeqs":[1,2,3],"data":`+userMsgID("u4")+"}"), nil)
	mustOK(t, err)
	if !reflect.DeepEqual(later.Nodes, seqsOf(0, 4)) {
		t.Fatal(later.Nodes)
	}
	plain, err := FoldSurface(evs(t, userEvent(0), userEvent(1),
		`{"type":"user/message","seq":2,"time":0,"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1},"sourceEventSeqs":[0,1],"data":`+userMsgID("u2")+"}"), nil)
	mustOK(t, err)
	if !reflect.DeepEqual(plain.Nodes, seqsOf(2)) {
		t.Fatal(plain.Nodes)
	}

	// A batch keeps system nodes isolated until it commits, then orders them.
	log := evs(t, systemText(0, "Head.", `"append"`, ``), userEvent(1), systemText(2, "Tail.", `"append"`, ``))
	manager := NewSurfaceManager(func() []SessionEvent { return log }, 0, nil)
	if !reflect.DeepEqual(systemSeqs(manager.SystemNodes()), []SessionSeq{0, 2}) {
		t.Fatal(manager.SystemNodes())
	}
	inserted := ev(t, systemText(3, "Inserted.", `{"op":"replace","startSeq":1,"endSeq":1}`, ``, 0, 1, 2))
	reset := ev(t, systemText(4, "", `{"op":"replace","startSeq":0,"endSeq":0}`, `,"reset":true,"sections":[]`, 0, 2, 3))
	commit, err := manager.PrepareBatch([]SessionEvent{inserted, reset})
	mustOK(t, err)
	if !reflect.DeepEqual(systemSeqs(manager.SystemNodes()), []SessionSeq{0, 2}) {
		t.Fatal(manager.SystemNodes())
	}
	log = append(log, inserted, reset)
	commit()
	want := []SystemSurfaceNode{{Seq: 4, IsEmpty: true}, {Seq: 3}, {Seq: 2}}
	if !reflect.DeepEqual(manager.SystemNodes(), want) {
		t.Fatal(manager.SystemNodes())
	}
	replay := NewSurfaceManager(func() []SessionEvent { return log }, 0, nil)
	if !reflect.DeepEqual(replay.SystemNodes(), manager.SystemNodes()) {
		t.Fatal(replay.SystemNodes())
	}

	// A seeded system message with the wrong role or source is refused.
	badRole := `{"type":"system/message","seq":0,"time":0,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"role":"user","id":"s0","content":[{"type":"text","text":"v1"}],"source":{"kind":"system-prompt"}}}}`
	_, err = NewSession("bad-role", evs(t, badRole), nil, nil, nil)
	mustErr(t, err, `message must have role "system"`)
	badSource := `{"type":"system/message","seq":0,"time":0,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{"role":"system","id":"s0","content":[{"type":"text","text":"v1"}],"source":{"kind":"user"}}}}`
	_, err = NewSession("bad-source", evs(t, badSource), nil, nil, nil)
	mustErr(t, err, "system-prompt source")
}

// systemSeqs projects system node seqs.
func systemSeqs(nodes []SystemSurfaceNode) []SessionSeq {
	out := make([]SessionSeq, len(nodes))
	for i, node := range nodes {
		out[i] = node.Seq
	}
	return out
}

// TestSurfaceDeveloperNodes ports DSH "rejects a mismatched developer role in
// %s at event admission" (user/message and developer/message), "retains an
// empty developer node while projecting no message", "rejects %s in user
// messages at Session admission" (tool-addition and tool-removal) and
// "retains developer blocks through append, replacement, and restoration".
func TestSurfaceDeveloperNodes(t *testing.T) {
	developer := `{"role":"developer","id":"d0","content":[],"source":{"kind":"test"}}`
	// A user/message carrying a developer message, and a developer/message
	// carrying a non-developer message, are both refused at admission.
	for i, c := range []struct{ typ, data string }{
		{EventUserMessage, developer},
		{EventDeveloperMessage, `{"turn":1,"step":1,"message":{"role":"user","id":"d0","content":[],"source":{"kind":"test"}}}`},
	} {
		probe, err := NewSession(SessionID("mismatched-"+itoa(i)), nil, nil, nil, nil)
		mustOK(t, err)
		_, err = probe.Append(c.typ, jv(t, c.data), &SurfaceIntent{SurfaceOp: AppendOp})
		mustErr(t, err, "must occur together")
	}

	// An empty developer node stays on the surface and projects no message.
	s, err := NewSession("empty-developer", nil, nil, nil, nil)
	mustOK(t, err)
	event, err := s.Append(EventDeveloperMessage, jv(t, `{"turn":1,"step":1,"message":`+developer+`}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	if messages, err := s.DeriveMessages(); err != nil || len(messages) != 0 {
		t.Fatal(messages, err)
	}
	if !reflect.DeepEqual(s.Surface().Nodes(), []SessionSeq{event.Seq}) {
		t.Fatal(s.Surface().Nodes())
	}
	restored, err := RestoreSession("empty-developer", s.Events(), s.Header(), 0, SeedSharedFrozen, nil)
	mustOK(t, err)
	if messages, err := restored.DeriveMessages(); err != nil || len(messages) != 0 {
		t.Fatal(messages, err)
	}

	// Tool changes in a user message are refused at admission.
	for _, block := range []string{"tool-addition", "tool-removal"} {
		_, err := s.Append(EventUserMessage, jv(t, `{"role":"user","id":"u1","content":[{"type":"`+block+`","toolName":"search"}],"source":{"kind":"test"}}`), &SurfaceIntent{SurfaceOp: AppendOp})
		mustErr(t, err, "developer role")
	}

	// Developer blocks survive append, replacement and restoration.
	uses, err := NewSession("developer", nil, nil, nil, nil)
	mustOK(t, err)
	header, err := uses.Append(EventRequestHeader, jv(t, `{"reason":"initial","header":{"config":{"provider":"test","model":"test"},"tools":[{"name":"search","description":"Search","parameters":{}}]}}`), nil)
	mustOK(t, err)
	first, err := uses.Append(EventDeveloperMessage, jv(t, `{"turn":1,"step":1,"headerSeq":`+itoa(int(header.Seq))+`,"message":{"role":"developer","id":"d1","content":[{"type":"tool-addition","toolName":"search"}],"source":{"kind":"test"}}}`), &SurfaceIntent{SurfaceOp: AppendOp})
	mustOK(t, err)
	messages, err := uses.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 1 || messages[0].Content[0].Type != "tool-addition" {
		t.Fatal(messages)
	}
	_, err = uses.Append(EventDeveloperMessage, jv(t, `{"turn":1,"step":1,"message":{"role":"developer","id":"d2","content":[{"type":"tool-removal","toolName":"search"}],"source":{"kind":"test"}}}`), &SurfaceIntent{SurfaceOp: ReplaceOp(first.Seq, first.Seq), SourceEventSeqs: []SessionSeq{first.Seq}})
	mustOK(t, err)
	messages, err = uses.DeriveMessages()
	mustOK(t, err)
	if len(messages) != 1 || messages[0].Content[0].Type != "tool-removal" {
		t.Fatal(messages)
	}
	back, err := RestoreSession("developer", uses.Events(), uses.Header(), 0, SeedSharedFrozen, nil)
	mustOK(t, err)
	restoredMessages, err := back.DeriveMessages()
	mustOK(t, err)
	if !reflect.DeepEqual(restoredMessages, messages) {
		t.Fatal(restoredMessages, messages)
	}
}

// TestSurfaceReplaceGenerationFoldsPendingDelta ports DSH "folds the pending
// log delta on access and counts replaces" (SurfaceManager.replaceGeneration).
func TestSurfaceReplaceGenerationFoldsPendingDelta(t *testing.T) {
	s, err := NewSession("gen", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	appendUser(t, s, "one")
	appendUser(t, s, "two")
	// Reading the generation first folds the pending delta itself.
	if s.Surface().ReplaceGeneration() != 0 {
		t.Fatal(s.Surface().ReplaceGeneration())
	}
	nodes := s.Surface().Nodes()
	_, err = s.Append(EventUserMessage, jv(t, `{"role":"user","id":"summary","content":[{"type":"text","text":"summary"}],"source":{"kind":"compact-checkpoint","compactionId":"surface-compaction-2"}}`), &SurfaceIntent{SurfaceOp: ReplaceOp(nodes[0], nodes[1]), SourceEventSeqs: []SessionSeq{nodes[0], nodes[1]}})
	mustOK(t, err)
	if s.Surface().ReplaceGeneration() != 1 {
		t.Fatal(s.Surface().ReplaceGeneration())
	}
}
