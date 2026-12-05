// Port of DSH packages/session/session-format-v3-to-v4/tests/relationships.spec.ts.
//
// The DSH spec exercises physical JSON, catalog relationship admission, and a
// detached @deepseek-ai/dsh-session Session adoption plus derivation; reopen
// stops after the catalog restore and adoptDetached continues with the ported
// Session.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var relStep = o(`{"turn":1,"step":1}`)
var relCall = o(`{"type":"tool-call","id":"call","name":"read","arguments":"{}"}`)

func row(typ string, data string) *sf.Object { return sf.NewObject("type", typ, "data", j(data)) }

// rowWith is row(type, { ...step, ...fields }).
func stepRow(typ string, fields string) *sf.Object {
	data := relStep.Clone()
	o(fields).Range(func(k string, v sf.Value) bool { data.Set(k, v); return true })
	return sf.NewObject("type", typ, "data", data)
}

func relUser(kind string) *sf.Object {
	return sf.NewObject("id", "input", "role", "user", "source", sf.NewObject("kind", kind), "content", j(`[{"type":"text","text":"input"}]`))
}

func relInput(kind string) *sf.Object {
	return sf.NewObject("type", "user/message", "data", relUser(kind), "surfaceOp", "append")
}

func relAssistant(content ...sf.Value) *sf.Object {
	if content == nil {
		content = sf.Arr(relCall)
	}
	data := relStep.With("stream", sf.Arr(), "message", sf.NewObject("id", "assistant", "role", "assistant",
		"source", o(`{"kind":"model","provider":"mock","model":"mock"}`), "content", content))
	return sf.NewObject("type", "assistant/message", "data", data, "surfaceOp", "append")
}

func relResult(id string, extra *sf.Object) *sf.Object {
	message := sf.NewObject("id", "result", "role", "tool", "source", sf.NewObject("kind", "tool", "callId", id), "toolCallId", id,
		"content", j(`[{"type":"text","text":"done"}]`))
	if extra != nil {
		extra.Range(func(k string, v sf.Value) bool { message.Set(k, v); return true })
	}
	return sf.NewObject("type", "tool/result", "data", relStep.With("message", message), "surfaceOp", "append")
}

func relBeginRows() []*sf.Object {
	return []*sf.Object{row("turn/start", `{"turn":1}`), sf.NewObject("type", "step/start", "data", relStep)}
}

func relEndRows() []*sf.Object {
	return []*sf.Object{sf.NewObject("type", "step/end", "data", relStep), row("turn/end", `{"turn":1,"reason":{"kind":"completed"}}`)}
}

func relToolCall() *sf.Object {
	return stepRow("tool/call", `{"callId":"call","name":"read","arguments":"{}"}`)
}

func relRequest() *sf.Object {
	return row("request/header", `{"reason":"initial","header":{"config":{"provider":"mock","model":"mock"}}}`)
}

// reopen exercises physical JSON and catalog relationship admission.
func reopen(input []*sf.Object, inherited int, seeded bool) (*sf.Artifact, error) {
	header := o(`{"type":"session","version":4,"id":"native-relations","createdAt":1,"delegationDepth":0}`).With("isSeeded", seeded)
	if seeded {
		header.Set("parentSession", "parent")
	}
	restore, err := sessionFormatCatalog.CreateRestore(header, strictCurrent)
	if err != nil {
		return nil, err
	}
	for seq, candidate := range input {
		encoded, err := encodeRoundTrip(sessionFormatCatalog, candidate.With("seq", seq, "time", seq+1))
		if err != nil {
			return nil, err
		}
		if err := restore.DecodeRow(encoded); err != nil {
			return nil, err
		}
	}
	artifact, err := restore.Finish()
	if err != nil {
		return nil, err
	}
	if artifact.InheritedEventCount != inherited {
		return nil, sf.Errorf("test: inheritedEventCount %d, expected %d", artifact.InheritedEventCount, inherited)
	}
	return artifact, nil
}

func relCompact() []*sf.Object {
	checkpoint := relInput("compact-checkpoint")
	checkpoint = checkpoint.With("data", relUser("compact-checkpoint").With("id", "checkpoint",
		"source", o(`{"kind":"compact-checkpoint","compactionId":"c","sourceCommandId":"cmd"}`)),
		"surfaceOp", o(`{"op":"replace","startSeq":1,"endSeq":1}`), "sourceEventSeqs", j(`[1,2,3]`))
	return []*sf.Object{
		row("turn/start", `{"turn":1}`), relInput("user"),
		row("compaction/start", `{"compactionId":"c","turn":1,"sourceCommandId":"cmd"}`),
		row("compaction/summary", `{"compactionId":"c","sourceCommandId":"cmd","summary":[{"type":"text","text":"summary"}],"shadowedRange":{"start":1,"end":1},"shadowedSeqs":[1],"shadowedTokenCount":1,"provider":"mock","model":"mock"}`),
		checkpoint,
		row("compaction/end", `{"compactionId":"c","sourceCommandId":"cmd","turn":1}`),
		row("turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
	}
}

func relChange(input []*sf.Object, index int, data string) []*sf.Object {
	out := make([]*sf.Object, len(input))
	for i, candidate := range input {
		out[i] = candidate
		if i == index {
			merged := candidate.At("data").(*sf.Object).Clone()
			o(data).Range(func(k string, v sf.Value) bool { merged.Set(k, v); return true })
			out[i] = candidate.With("data", merged)
		}
	}
	return out
}

func mergeData(candidate *sf.Object, changes string) *sf.Object {
	merged := candidate.At("data").(*sf.Object).Clone()
	if changes != "" {
		o(changes).Range(func(k string, v sf.Value) bool { merged.Set(k, v); return true })
	}
	return candidate.With("data", merged)
}

func relRetry(changes string) *sf.Object {
	return mergeData(stepRow("llm/retry", `{"retryId":"retry","retry":1,"provider":"mock","policyKey":"policy"}`), changes)
}

func relRetryStart(changes string) *sf.Object {
	return mergeData(stepRow("llm/retry-started", `{"retryId":"retry","retry":1}`), changes)
}

func relDispatch(kind string, changes string) *sf.Object {
	typ := "tool/ptc-dispatch"
	if kind == "start" {
		typ = "tool/ptc-dispatch-start"
	}
	return mergeData(row(typ, `{"rootCallId":"root","parentCallId":"root","subCallId":"child","name":"read","arguments":{"a":1,"b":2}}`), changes)
}

func expectReopenError(t *testing.T, input []*sf.Object) {
	t.Helper()
	_, err := reopen(input, 0, false)
	expectAnyError(t, err)
}

func expectReopen(t *testing.T, input []*sf.Object) *sf.Artifact {
	t.Helper()
	artifact, err := reopen(input, 0, false)
	expectNoError(t, err)
	return artifact
}

func TestMandatoryV4LifecycleRestoration(t *testing.T) {
	begin, end, assistant, toolCall, request, result := relBeginRows, relEndRows, relAssistant, relToolCall, relRequest, relResult
	input := relInput

	t.Run("retains valid ordinary tool exchanges and open interrupted tails", func(t *testing.T) {
		all := rows(begin(), input("user"), request(), assistant(), toolCall(), result("call", nil), end())
		expectEqual(t, derivedRoles(t, adoptDetached(t, expectReopen(t, all))), j(`["user","assistant","tool"]`))
		for length := 0; length < len(all); length++ {
			expectReopen(t, all[:length])
		}
	})

	for _, c := range []struct {
		name string
		rows []*sf.Object
	}{
		{"turn order", rows(row("turn/start", `{"turn":2}`))},
		{"duplicate turn", rows(row("turn/start", `{"turn":1}`), row("turn/start", `{"turn":1}`))},
		{"unopened turn end", rows(row("turn/end", `{"turn":1}`))},
		{"open step at turn end", rows(begin(), row("turn/end", `{"turn":1}`))},
		{"unopened step", rows(sf.NewObject("type", "step/start", "data", relStep))},
		{"step sequence", rows(row("turn/start", `{"turn":1}`), row("step/start", `{"turn":1,"step":2}`))},
		{"mismatched step end", rows(begin(), row("step/end", `{"turn":2,"step":1}`))},
		{"assistant outside step", rows(assistant(sf.Arr()...))},
		{"assistant attempt outside step", rows(stepRow("assistant/attempt", `{"stream":[]}`))},
		{"tool without advertisement", rows(begin(), toolCall())},
		{"result without advertisement", rows(begin(), result("call", nil))},
		{"repeated advertisement", rows(begin(), assistant(relCall, relCall))},
		{"changed tool name", rows(begin(), assistant(), stepRow("tool/call", `{"callId":"call","name":"other","arguments":"{}"}`))},
		{"changed tool arguments", rows(begin(), assistant(), stepRow("tool/call", `{"callId":"call","name":"read","arguments":"[]"}`))},
		{"repeated start", rows(begin(), assistant(), toolCall(), toolCall())},
		{"unstarted success", rows(begin(), assistant(), result("call", nil))},
		{"repeated result", rows(begin(), assistant(), toolCall(), result("call", nil), result("call", nil))},
		{"unresolved advertised call", rows(begin(), assistant(), end())},
		{"unresolved started call", rows(begin(), assistant(), toolCall(), end())},
		{"header outside turn", rows(request())},
		{"context outside turn", rows(row("request/context", `{"provider":"mock","model":"mock"}`))},
	} {
		t.Run("rejects "+c.name, func(t *testing.T) { expectReopenError(t, c.rows) })
	}

	t.Run("accepts exact not-started repairs with preserved historical identity suffixes", func(t *testing.T) {
		repaired := result("call", o(`{"id":"interrupted-tool-result-call-200","isError":true,"content":[{"type":"text","text":"The tool call was interrupted before the Harness recorded it as started. Retry it if it is still needed."}]}`))
		repaired.At("data").(*sf.Object).Set("error", o(`{"name":"ToolNotStartedError","code":"TOOL_NOT_STARTED"}`))
		expectReopen(t, rows(begin(), assistant(), repaired, end()))
		repairedData := repaired.At("data").(*sf.Object)
		for _, extra := range []string{`{"id":"made-up"}`, `{"id":"interrupted-tool-result-call-01"}`, `{"id":"interrupted-tool-result-call-9007199254740992"}`,
			`{"content":[]}`, `{"content":[{"type":"text","text":"invented repair"}]}`} {
			message := repairedData.At("message").(*sf.Object).Clone()
			o(extra).Range(func(k string, v sf.Value) bool { message.Set(k, v); return true })
			expectReopenError(t, rows(begin(), assistant(), repaired.With("data", repairedData.With("message", message))))
		}
		expectReopenError(t, rows(begin(), assistant(), repaired.With("sourceEventSeqs", j(`[2]`))))
		expectReopenError(t, rows(begin(), assistant(), repaired.With("data", repairedData.With("error", o(`{"name":"OtherError","code":"TOOL_NOT_STARTED"}`)))))
	})

	t.Run("preserves ignorable payloads and unknown attribution metadata", func(t *testing.T) {
		message := relUser("external").With("source", o(`{"kind":"external","__proto__":{"x":1},"meta":{"a":2}}`))
		opaque := o(`{"type":"external/event","data":{"arbitrary":true},"ignorable":true}`)
		restored := expectReopen(t, rows(opaque, input("user").With("data", message)))
		expectEqual(t, restored.Events[0].At("data"), opaque.At("data"))
		expectEqual(t, restored.Events[1].At("data").(*sf.Object).At("source"), message.At("source"))
		messages := must(adoptDetached(t, restored).DeriveMessages())
		if len(messages) != 1 {
			t.Fatalf("derived %d messages", len(messages))
		}
		expectJSON(t, messageSourceValue(t, messages[0]), `{"kind":"external","__proto__":{"x":1},"meta":{"a":2}}`)
	})
}

func TestMandatoryV4CompactionRestoration(t *testing.T) {
	compact := relCompact
	t.Run("retains matching checkpoint sources and inherited unfinished compactions", func(t *testing.T) {
		restored := expectReopen(t, compact())
		expectJSON(t, restored.Events[4].At("data").(*sf.Object).At("source"), `{"kind":"compact-checkpoint","compactionId":"c","sourceCommandId":"cmd"}`)
		messages := must(adoptDetached(t, restored).DeriveMessages())
		if len(messages) != 1 {
			t.Fatalf("derived %d messages", len(messages))
		}
		expectJSON(t, messageSourceValue(t, messages[0]), `{"kind":"compact-checkpoint","compactionId":"c","sourceCommandId":"cmd"}`)
		inherited := rows(row("compaction/start", `{"compactionId":"old","turn":null}`), relBeginRows(), relEndRows(), row("session/end-seed", `{"inherited":true}`))
		_, err := reopen(inherited, 5, true)
		expectNoError(t, err)
		expectReopen(t, rows(row("compaction/start", `{"compactionId":"c","turn":null}`), row("compaction/end", `{"compactionId":"c","turn":null,"error":"cancelled"}`)))
		expectReopen(t, compact()[:5])
	})

	for _, c := range []struct {
		name string
		rows []*sf.Object
	}{
		{"checkpoint identity", relChange(compact(), 4, `{"source":{"kind":"compact-checkpoint","compactionId":"WRONG","sourceCommandId":"cmd"}}`)},
		{"checkpoint command", relChange(compact(), 4, `{"source":{"kind":"compact-checkpoint","compactionId":"c","sourceCommandId":"WRONG"}}`)},
		{"summary identity", relChange(compact(), 3, `{"compactionId":"WRONG"}`)},
		{"end identity", relChange(compact(), 5, `{"compactionId":"WRONG"}`)},
		{"end turn", relChange(compact(), 5, `{"turn":null}`)},
		{"start turn", relChange(compact(), 2, `{"turn":null}`)},
		{"wrong span", relChange(compact(), 3, `{"shadowedSeqs":[]}`)},
		{"missing span", relChange(compact(), 3, `{"shadowedRange":{"start":0,"end":0},"shadowedSeqs":[0]}`)},
		{"overlap", rows(compact()[:3], row("compaction/start", `{"compactionId":"second","turn":1}`))},
		{"repeated summary", rows(compact()[:4], compact()[3])},
		{"success without summary", rows(compact()[:3], compact()[5])},
		{"turn closes transaction", rows(compact()[:3], compact()[6])},
		{"unowned end", rows(row("compaction/end", `{"compactionId":"c","turn":null}`))},
	} {
		t.Run("rejects "+c.name, func(t *testing.T) { expectReopenError(t, c.rows) })
	}
}

func TestMandatoryV4DependentEventRestoration(t *testing.T) {
	begin, end, dispatch, retry, retryStart, request := relBeginRows, relEndRows, relDispatch, relRetry, relRetryStart, relRequest

	t.Run("accepts PTC nesting and settlements with equal argument objects", func(t *testing.T) {
		expectReopen(t, rows(begin(), dispatch("start", ""), dispatch("start", `{"subCallId":"grandchild","parentCallId":"child"}`),
			dispatch("end", `{"subCallId":"grandchild","parentCallId":"child"}`), dispatch("end", `{"arguments":{"b":2,"a":1}}`), end()))
	})

	for _, c := range []struct {
		name string
		rows []*sf.Object
	}{
		{"outside turn", rows(dispatch("start", ""))},
		{"without start", rows(begin(), dispatch("end", ""))},
		{"duplicate start", rows(begin(), dispatch("start", ""), dispatch("start", ""))},
		{"duplicate settlement", rows(begin(), dispatch("start", ""), dispatch("end", ""), dispatch("end", ""))},
		{"unknown parent", rows(begin(), dispatch("start", `{"parentCallId":"unknown"}`))},
		{"root changes", rows(begin(), dispatch("start", ""), dispatch("end", `{"rootCallId":"different"}`))},
		{"arguments change", rows(begin(), dispatch("start", ""), dispatch("end", `{"arguments":{}}`))},
		{"name changes", rows(begin(), dispatch("start", ""), dispatch("end", `{"name":"different"}`))},
	} {
		t.Run("rejects PTC "+c.name, func(t *testing.T) { expectReopenError(t, c.rows) })
	}

	t.Run("accepts retry chains, including retries scheduled after the step ends", func(t *testing.T) {
		expectReopen(t, rows(begin(), request(), retry(""), retryStart(""), retry(`{"retry":2}`), retryStart(`{"retry":2}`),
			sf.NewObject("type", "step/end", "data", relStep), retry(`{"retry":3}`), row("turn/end", `{"turn":1,"reason":{"kind":"completed"}}`)))
	})

	for _, c := range []struct {
		name string
		rows []*sf.Object
	}{
		{"outside turn", rows(retry(""))},
		{"wrong step", rows(begin(), request(), retry(`{"step":2}`))},
		{"wrong provider", rows(begin(), request(), retry(`{"provider":"other"}`))},
		{"skip attempt", rows(begin(), request(), retry(`{"retry":2}`))},
		{"changed identity", rows(begin(), request(), retry(""), retry(`{"retry":2,"retryId":"other"}`))},
		{"reused identity", rows(begin(), request(), retry(""), retry(`{"policyKey":"other"}`))},
		{"unpaired start", rows(retryStart(""))},
		{"changed start coordinates", rows(begin(), request(), retry(""), retryStart(`{"step":2}`))},
		{"duplicate start", rows(begin(), request(), retry(""), retryStart(""), retryStart(""))},
	} {
		t.Run("rejects retry "+c.name, func(t *testing.T) { expectReopenError(t, c.rows) })
	}

	t.Run("requires command completion to cite its run and an earlier non-command success event", func(t *testing.T) {
		run := row("command/run", `{"commandId":"cmd","name":"test","source":{"kind":"user"}}`)
		done := row("command/done", `{"commandId":"cmd","kind":"success","sourceEventSeq":1}`)
		expectReopen(t, rows(run, relInput("user"), done, row("command/done", `{"commandId":"cmd","kind":"error"}`)))
		for _, input := range [][]*sf.Object{rows(done), rows(run, run), rows(run, done),
			rows(run, relInput("user"), mergeData(done, `{"kind":"error"}`)), rows(run, relInput("user"), mergeData(done, `{"sourceEventSeq":10}`))} {
			expectReopenError(t, input)
		}
	})

	t.Run("requires titles and durable title requests to cite earlier human messages", func(t *testing.T) {
		title := row("session/title", `{"title":"Example","source":{"kind":"generated"},"messageSeqs":[0]}`)
		requestTitle := sf.NewObject("type", "session/title-llm-request", "data", sf.NewObject("messageSeqs", j(`[0]`),
			"messages", sf.Arr(relUser("dsh-session-title-llm").With("content", j(`[{"type":"text","text":"historical frame with original coordinates"}]`)))))
		expectReopen(t, rows(relInput("user"), title, requestTitle, row("session/title", `{"title":"Manual","source":{"kind":"user"},"messageSeqs":[]}`)))
		for _, input := range [][]*sf.Object{
			rows(relInput("external"), title),
			rows(relInput("user"), mergeData(title, `{"source":{"kind":"user"}}`)),
			rows(relInput("user"), mergeData(title, `{"messageSeqs":[0,0]}`)),
			rows(relInput("user"), mergeData(title, `{"messageSeqs":[1]}`)),
			rows(relInput("user"), requestTitle.With("data", requestTitle.At("data").(*sf.Object).With("messages", sf.Arr(relUser("user"))))),
			rows(relInput("user"), mergeData(requestTitle, `{"messageSeqs":[]}`)),
		} {
			expectReopenError(t, input)
		}
	})
}

func TestV4ProtectedSystemSurfaceAndMalformedRelationshipInputs(t *testing.T) {
	begin, end := relBeginRows, relEndRows
	system := func() *sf.Object {
		return stepRow("system/message", `{"message":{"id":"system","role":"system","source":{"kind":"system-prompt"},"content":[{"type":"text","text":"system"}]}}`).With("surfaceOp", "append")
	}

	t.Run("keeps the first system head protected across exact replacements", func(t *testing.T) {
		replacement := system().With("surfaceOp", o(`{"op":"replace","startSeq":2,"endSeq":2}`), "sourceEventSeqs", j(`[2]`))
		expectReopen(t, rows(begin(), system(), relInput("user"), replacement, system(), end()))
		prune := row("compaction/prune", `{"shadowedRange":{"start":3,"end":3},"shadowedSeqs":[3],"shadowedTokenCount":1}`)
		expectReopen(t, rows(begin(), system(), relInput("user"), prune, end()))
		for _, input := range [][]*sf.Object{
			rows(begin(), relInput("user"), system()),
			rows(begin(), relInput("user"), replacement.With("sourceEventSeqs", j(`[2]`))),
			rows(begin(), system(), relInput("user").With("surfaceOp", o(`{"op":"replace","startSeq":2,"endSeq":2}`), "sourceEventSeqs", j(`[2]`))),
			rows(begin(), system(), relInput("user"), replacement.With("surfaceOp", o(`{"op":"replace","startSeq":2,"endSeq":3}`), "sourceEventSeqs", j(`[2,3]`))),
			rows(begin(), system(), relInput("user"), replacement.With("surfaceOp", o(`{"op":"replace","startSeq":0,"endSeq":0}`))),
			rows(begin(), system(), relInput("user"), replacement.With("surfaceOp", o(`{"op":"replace","startSeq":3,"endSeq":2}`))),
			rows(begin(), system(), relInput("user"), replacement.With("sourceEventSeqs", j(`[0]`))),
			rows(begin(), system(), row("compaction/prune", `{"shadowedRange":{"start":2,"end":2},"shadowedSeqs":[2]}`)),
		} {
			expectReopenError(t, input)
		}
	})

	t.Run("rejects malformed relationship values and mismatched inherited transaction ownership", func(t *testing.T) {
		expectReopenError(t, rows(row("command/run", `{"commandId":""}`)))
		expectReopenError(t, rows(row("session/title", `{"messageSeqs":null}`)))
		inherited := rows(
			row("compaction/start", `{"compactionId":"old","turn":null}`), row("turn/start", `{"turn":1}`), relInput("user"),
			row("compaction/summary", `{"compactionId":"old","shadowedRange":{"start":2,"end":2},"shadowedSeqs":[2]}`),
			row("turn/end", `{"turn":1,"reason":{"kind":"completed"}}`), row("session/end-seed", `{"inherited":true}`),
		)
		_, err := reopen(inherited, 5, true)
		expectError(t, err, `does not match the open turn`)
	})
}
