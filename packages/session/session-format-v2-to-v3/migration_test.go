// Port of DSH packages/session/session-format-v2-to-v3/tests/migration.spec.ts.
//
// DSH deep-freezes some inputs; Go has no frozen objects, so the port checks
// non-mutation by comparing JSON images before and after instead.

package sessionformatv2tov3

import (
	"iter"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const mHeader = `{"version":2,"id":"identity","createdAt":1,"isSeeded":false,"delegationDepth":0}`

func mRequest(system ...string) *sf.Object {
	header := sf.NewObject("config", j(`{"provider":"mock","model":"mock"}`))
	if len(system) > 0 {
		header.Set("system", system[0])
	}
	return sf.NewObject("header", header, "reason", "initial")
}

func mUser(id ...string) *sf.Object {
	name := "user"
	if len(id) > 0 {
		name = id[0]
	}
	return sf.NewObject("role", "user", "id", name, "source", j(`{"kind":"user"}`), "content", []sf.Value{sf.NewObject("type", "text", "text", name)})
}

func mEvent(typ string, d sf.Value, surfaceOp ...sf.Value) sf.Event {
	e := sf.NewObject("type", typ, "seq", 0, "time", 42, "data", d)
	if len(surfaceOp) > 0 {
		e.Set("surfaceOp", surfaceOp[0])
	}
	return e
}

func mOpening() []sf.Event {
	return []sf.Event{mEvent("turn/start", j(`{"turn":1}`)), mEvent("step/start", j(`{"turn":1,"step":1}`))}
}

type mStage struct {
	target    sf.Header
	value     sf.MigrationStage
	collector *sf.EventCollector
}

func newMStage(t *testing.T, source *sf.Object, cut sf.OptionalCount) mStage {
	t.Helper()
	if source == nil {
		source = o(mHeader)
	}
	target, err := SessionFormatV2ToV3.MigrateHeader(source)
	expectNoError(t, err)
	value, err := SessionFormatV2ToV3.CreateStage(sf.MigrationStageInput{SourceHeader: source, TargetHeader: target, SourceInheritedEventCount: cut, SourceKind: "decoded"})
	expectNoError(t, err)
	return mStage{target: target, value: value, collector: &sf.EventCollector{}}
}

var mKnown = set("feedback/message-put", "feedback/message-delete")

func mMigrateWith(events []sf.Event, source *sf.Object, cut sf.OptionalCount) (*sf.Artifact, error) {
	if source == nil {
		source = o(mHeader)
	}
	artifact, err := runStage(source, cut, "decoded", denseEvents(events))
	if err != nil {
		return nil, err
	}
	return RestoreReleasedV3Artifact(artifact, mKnown)
}

func mMigrate(events ...sf.Event) (*sf.Artifact, error) {
	return mMigrateWith(events, nil, sf.Count(0))
}

func mustMigrate(t *testing.T, events ...sf.Event) *sf.Artifact {
	t.Helper()
	out, err := mMigrate(events...)
	expectNoError(t, err)
	return out
}

func mRequests(events []sf.Event, version int) []sf.Value {
	surface := []sf.Event{}
	result := []sf.Value{}
	startKey, endKey := "start", "end"
	if version == 3 {
		startKey, endKey = "startSeq", "endSeq"
	}
	indexOf := func(seq sf.Value) int {
		for i, x := range surface {
			if sf.StrictEqual(x.At("seq"), seq) {
				return i
			}
		}
		return -1
	}
	for _, e := range events {
		if op := e.At("surfaceOp"); op == "append" {
			surface = append(surface, e)
		} else if !sf.IsUndefined(op) {
			operation := op.(*sf.Object)
			start, end := indexOf(operation.At(startKey)), indexOf(operation.At(endKey))
			surface = append(surface[:start], append([]sf.Event{e}, surface[end+1:]...)...)
		}
		if eventType(e) == "request/header" {
			h := data(e).At("header").(*sf.Object)
			prompt, _ := h.At("system").(string)
			messages := []sf.Value{}
			for _, x := range surface {
				m := data(x)
				if eventType(x) != "user/message" {
					m = m.At("message").(*sf.Object)
				}
				content, _ := sf.AsArray(m.At("content"))
				if eventType(x) == "system/message" && len(content) == 0 {
					continue
				}
				messages = append(messages, sf.NewObject("role", m.At("role"), "content", m.At("content")))
			}
			if version == 2 && prompt != "" {
				messages = append([]sf.Value{sf.NewObject("role", "system", "content", []sf.Value{sf.NewObject("type", "text", "text", prompt)})}, messages...)
			}
			result = append(result, messages)
		}
	}
	return result
}

type testRun struct {
	runType string
	first   int
	count   int
	events  []sf.Event
}

func (r *testRun) RunType() string { return r.runType }
func (r *testRun) FirstSeq() int   { return r.first }
func (r *testRun) EventCount() int { return r.count }
func (r *testRun) Expand() iter.Seq[sf.Event] {
	return func(yield func(sf.Event) bool) {
		for _, e := range r.events {
			if !yield(e) {
				return
			}
		}
	}
}

func systemIDs(artifact *sf.Artifact) []string {
	out := []string{}
	for _, e := range systemsOf(artifact) {
		out = append(out, systemID(e).(string))
	}
	return out
}

func TestStreamingV2SystemPromptMigration(t *testing.T) {
	header := o(mHeader)
	t.Run("emits an empty head immediately after first step, preserves chronology, and captures changed and cleared prompts", func(t *testing.T) {
		input := denseEvents(concat(mOpening(), []sf.Event{mEvent("user/message", mUser(), "append"), mEvent("request/header", mRequest("first")), mEvent("request/header", mRequest("first")), mEvent("request/header", mRequest("changed")), mEvent("request/header", mRequest()), mEvent("request/header", mRequest(""))}))
		h := newMStage(t, nil, sf.UnknownCount)
		expectNoError(t, h.value.TransformEvent(input[0], h.collector))
		if len(h.collector.Values) != 1 {
			t.Fatal(len(h.collector.Values))
		}
		expectNoError(t, h.value.TransformEvent(input[1], h.collector))
		types := []sf.Value{}
		for _, e := range h.collector.Values {
			types = append(types, e.At("type"))
		}
		expectEqual(t, types, j(`["turn/start","step/start","system/message"]`))
		for _, e := range input[2:] {
			expectNoError(t, h.value.TransformEvent(e, h.collector))
		}
		if cut, err := h.value.Finish(h.collector); err != nil || cut != 0 {
			t.Fatal(cut, err)
		}
		output := mustMigrate(t, input...)
		if n := len(systemsOf(output)); n != 4 {
			t.Fatal(n)
		}
		expectEqual(t, mRequests(output.Events, 3), mRequests(input, 2))
		kept, want := []sf.Value{}, []sf.Value{}
		for _, e := range filterEvents(output.Events, notType("system/message")) {
			kept = append(kept, []sf.Value{e.At("type"), e.At("time")})
		}
		for _, e := range input {
			want = append(want, []sf.Value{e.At("type"), e.At("time")})
		}
		expectEqual(t, kept, want)
		for _, e := range filterEvents(output.Events, ofType("request/header")) {
			if data(e).At("header").(*sf.Object).Has("system") {
				t.Fatal("header.system retained")
			}
		}
		expectArtifactEqual(t, mustMigrate(t, input...), output)
		expectEqual(t, input[3].At("data"), mRequest("first"))
	})

	t.Run("remaps exact local ranges and lists without putting the head inside compaction", func(t *testing.T) {
		source := denseEvents(concat(mOpening(), []sf.Event{
			mEvent("user/message", mUser("a"), "append"), mEvent("request/header", mRequest("sys")), mEvent("user/message", mUser("b"), "append"),
			mEvent("compaction/prune", j(`{"shadowedRange":{"start":2,"end":4},"shadowedSeqs":[2,4],"shadowedTokenCount":20}`)),
			mEvent("user/message", mUser("replacement"), j(`{"op":"replace","start":2,"end":4}`)).With("sourceEventSeqs", sf.Arr(2, 4)),
			mEvent("command/run", j(`{"commandId":"c","name":"x","source":{"kind":"user"}}`)),
			mEvent("command/done", j(`{"commandId":"c","kind":"success","sourceEventSeq":6}`)),
			mEvent("session/title", j(`{"title":"title","messageSeqs":[2,4],"source":{"kind":"fallback"}}`)),
		}))
		target := mustMigrate(t, source...)
		mapped := filterEvents(target.Events, notType("system/message"))
		prune := data(mapped[5])
		expectEqual(t, prune.At("shadowedSeqs"), []sf.Value{mapped[2].At("seq"), mapped[4].At("seq")})
		expectEqual(t, mapped[6].At("sourceEventSeqs"), prune.At("shadowedSeqs"))
		expectEqual(t, data(mapped[8]).At("sourceEventSeq"), mapped[6].At("seq"))
		expectEqual(t, data(mapped[9]).At("messageSeqs"), prune.At("shadowedSeqs"))
		events := make([]sf.Event, len(target.Events))
		for i, e := range target.Events {
			events[i] = e
			if eventType(e) == "compaction/prune" {
				events[i] = e.With("data", data(e).With("shadowedRange", j(`{"start":4,"end":4}`), "shadowedSeqs", sf.Arr(4)))
			}
		}
		_, err := RestoreReleasedV3Artifact(&sf.Artifact{Header: target.Header, InheritedEventCount: target.InheritedEventCount, Events: events}, noKnown())
		expectError(t, err, `protected`)
	})

	t.Run("keeps headerless aborted steps and metadata-only logs without inventing a tail request", func(t *testing.T) {
		if n := len(mustMigrate(t).Events); n != 0 {
			t.Fatal(n)
		}
		if typ := eventType(last(mustMigrate(t, concat(mOpening(), []sf.Event{mEvent("user/message", mUser(), "append")})...).Events)); typ != "user/message" {
			t.Fatal(typ)
		}
		if n := len(mustMigrate(t, mEvent("feedback/record", j(`{"text":"metadata"}`))).Events); n != 1 {
			t.Fatal(n)
		}
	})

	t.Run("detects deterministic head and update identity collisions with source messages in either order", func(t *testing.T) {
		input := concat(mOpening(), []sf.Event{mEvent("user/message", mUser(), "append"), mEvent("request/header", mRequest("system"))})
		output := mustMigrate(t, input...)
		for _, id := range systemIDs(output) {
			_, err := mMigrate(concat(mOpening(), []sf.Event{mEvent("user/message", mUser(id), "append"), mEvent("request/header", mRequest("system"))})...)
			expectError(t, err, `collides`)
		}
		priorInbox := mEvent("agent/inbox/spliced", sf.NewObject("target", "next-turn", "start", 0, "inserted", []sf.Value{mUser("placeholder")}))
		shifted := mustMigrate(t, concat([]sf.Event{priorInbox}, input)...)
		id := systemIDs(shifted)[0]
		_, err := mMigrate(concat([]sf.Event{mEvent("agent/inbox/spliced", sf.NewObject("target", "next-turn", "start", 0, "inserted", []sf.Value{mUser(id)}))}, input)...)
		expectError(t, err, `collides`)
	})

	t.Run("refuses pre-step surfaces and changed prompts outside a step rather than reorder source history", func(t *testing.T) {
		_, err := mMigrate(concat([]sf.Event{mEvent("user/message", mUser(), "append")}, mOpening())...)
		expectError(t, err, `before first step`)
		_, err = mMigrate(mEvent("turn/start", j(`{"turn":1}`)), mEvent("request/header", mRequest("early")), mEvent("step/start", j(`{"turn":1,"step":1}`)))
		expectError(t, err, `outside an open step`)
		_, err = mMigrate(concat(mOpening(), []sf.Event{mEvent("step/end", j(`{"turn":1,"step":1}`)), mEvent("request/header", mRequest("late"))})...)
		expectError(t, err, `outside an open step`)
	})

	for _, version := range []sf.Value{sf.Undefined, 0.0, 1.0, 2.0} {
		t.Run("preserves delivery generation coordinates ("+jsString(version)+") and validates ownership before promotion", func(t *testing.T) {
			markerData := sf.NewObject("sessionId", "identity", "throughSeq", 1)
			if !sf.IsUndefined(version) {
				markerData.Set("sessionFormatVersion", version)
			}
			marker := mEvent("session-log-deepseek/delivery-accepted", markerData)
			target := mustMigrate(t, concat(mOpening(), []sf.Event{marker})...)
			expectEqual(t, last(target.Events).At("data"), marker.At("data"))
			_, err := mMigrate(concat(mOpening(), []sf.Event{marker.With("data", markerData.With("sessionId", "foreign", "sessionFormatVersion", 2))})...)
			expectError(t, err, `wrong Session`)
		})
	}

	t.Run("derives unknown seeded cuts after insertion and isolates simultaneous stages", func(t *testing.T) {
		source := header.With("isSeeded", true, "parentSession", "parent")
		events := denseEvents(concat(mOpening(), []sf.Event{mEvent("request/header", mRequest("seed")), mEvent("session-log-deepseek/delivery-accepted", j(`{"sessionId":"parent","throughSeq":1,"sessionFormatVersion":2}`)), mEvent("session/end-seed", j(`{"inherited":true}`))}))
		a := newMStage(t, source, sf.UnknownCount)
		b := newMStage(t, nil, sf.UnknownCount)
		if a.value.HeaderInheritedEventCount().Known {
			t.Fatal("expected an unknown header count")
		}
		if c := b.value.HeaderInheritedEventCount(); !c.Known || c.Value != 0 {
			t.Fatal(c)
		}
		for _, e := range events {
			expectNoError(t, a.value.TransformEvent(e, a.collector))
		}
		if cut, err := a.value.Finish(a.collector); err != nil || cut != 6 {
			t.Fatal(cut, err)
		}
		if cut, err := b.value.Finish(b.collector); err != nil || cut != 0 {
			t.Fatal(cut, err)
		}
		out, err := mMigrateWith(events, source, sf.Count(4))
		expectNoError(t, err)
		if out.InheritedEventCount != 6 {
			t.Fatal(out.InheritedEventCount)
		}
		_, err = mMigrateWith(events, source, sf.Count(3))
		expectError(t, err, `source cut`)
		_, err = mMigrateWith([]sf.Event{}, source, sf.UnknownCount)
		expectError(t, err, `inherited`)
		_, err = mMigrate(mEvent("session/end-seed", j(`{"inherited":true}`)))
		expectError(t, err, `inherited`)
	})

	t.Run("preserves exact TOOL_NOT_STARTED message IDs through coordinate shifts", func(t *testing.T) {
		callID := "call-with-dashes"
		assistant := mEvent("assistant/message", j(`{"turn":1,"step":1,"stream":[],"message":{"id":"assistant","role":"assistant","content":[{"type":"tool-call","id":"`+callID+`","name":"test","arguments":"{}"}],"source":{"kind":"model","provider":"mock","model":"mock"}}}`), "append")
		repair := mEvent("tool/result", j(`{"turn":1,"step":1,"error":{"name":"ToolNotStartedError","code":"TOOL_NOT_STARTED"},"message":{"id":"interrupted-tool-result-`+callID+`-4","role":"user","source":{"kind":"tool","callId":"`+callID+`"},"content":[{"type":"tool-result","toolCallId":"`+callID+`","isError":true,"content":[{"type":"text","text":"The tool call was interrupted before the Harness recorded it as started. Retry it if it is still needed."}]}]}}`), "append")
		input := concat(mOpening(), []sf.Event{mEvent("request/header", mRequest("system")), assistant, repair, mEvent("step/end", j(`{"turn":1,"step":1}`))})
		target := mustMigrate(t, input...)
		result := findEvent(target.Events, ofType("tool/result"))
		expectEqual(t, result.At("data"), repair.At("data"))
		if num(result.At("seq")) != 6 {
			t.Fatal(result.At("seq"))
		}
		d := data(repair)
		message := d.At("message").(*sf.Object)
		historical := repair.With("data", d.With("message", message.With("id", "interrupted-tool-result-"+callID+"-999")))
		inherited := mustMigrate(t, concat(input[:4], []sf.Event{historical}, input[5:])...)
		expectEqual(t, findEvent(inherited.Events, ofType("tool/result")).At("data"), historical.At("data"))
		expectRestoredSame(t, inherited)
		_, err := mMigrate(concat(input[:4], []sf.Event{repair.With("data", d.With("message", message.With("id", "arbitrary-repair-id")))})...)
		expectError(t, err, `canonical historical`)
	})

	t.Run("preserves other-session captures, workflow-local seq, and model input containing source numbers", func(t *testing.T) {
		reference := j(`{"kind":"session-reference","form":"recall","version":1,"references":[{"sessionId":"other","label":"other","capturedThroughSeq":99,"capturedFormatVersion":2,"compacted":false,"originalMessages":1,"retainedMessages":1,"omittedMessages":0,"omittedBytes":0,"truncated":false,"inputIndex":0}]}`)
		input := concat(mOpening(), []sf.Event{
			mEvent("user/message", mUser().With("source", reference), "append"),
			mEvent("tool-workflow/agent-start", j(`{"runId":"run","seq":99,"label":"child","childId":"other"}`)),
			mEvent("user/message", mUser("human"), "append"),
			mEvent("session/title-llm-request", sf.NewObject("titleProvider", "mock", "messageSeqs", sf.Arr(4), "route", j(`{"provider":"mock","model":"mock"}`), "system", "title system",
				"messages", []sf.Value{mUser("title").With("source", j(`{"kind":"plugin","plugin":"dsh-session-title-llm"}`), "content", j(`[{"type":"text","text":"source seq=4 (preserved model input)"}]`))}, "maxTokens", 20)),
		})
		target := mustMigrate(t, input...)
		kept := filterEvents(target.Events, notType("system/message"))
		expectEqual(t, kept[2].At("data"), input[2].At("data"))
		expectEqual(t, kept[3].At("data"), input[3].At("data"))
		expectEqual(t, data(kept[5]).At("messageSeqs"), sf.Arr(5))
		expectEqual(t, data(kept[5]).At("messages"), data(input[5]).At("messages"))
	})

	t.Run("expands compact input incrementally through independent stage state", func(t *testing.T) {
		h := newMStage(t, nil, sf.UnknownCount)
		input := denseEvents(concat(mOpening(), []sf.Event{mEvent("request/header", mRequest("run"))}))
		expectNoError(t, h.value.TransformRun(&testRun{runType: "test", first: 0, count: 3, events: input}, h.collector))
		if cut, err := h.value.Finish(h.collector); err != nil || cut != 0 {
			t.Fatal(cut, err)
		}
		expectEqual(t, eventsValue(h.collector.Values), eventsValue(mustMigrate(t, input...).Events))
	})

	for _, version := range []int{0, 1} {
		t.Run("derives the inherited cut after V"+sf.FormatNumber(float64(version))+" assistant chunks collapse upstream", func(t *testing.T) {
			chunks := []sf.Event{
				mEvent("assistant/chunk", j(`{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`)),
				mEvent("assistant/chunk", j(`{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`)),
			}
			assistant := mEvent("assistant/message", j(`{"turn":1,"step":1,"message":{"id":"assistant","role":"assistant","source":{"kind":"model","provider":"mock","model":"mock"},"content":[{"type":"text","text":"hello"}]}}`), "append").With("sourceEventSeqs", sf.Arr(3, 4))
			source := denseEvents(concat(mOpening(), []sf.Event{mEvent("request/header", mRequest("seed"))}, chunks, []sf.Event{assistant, mEvent("step/end", j(`{"turn":1,"step":1}`)), mEvent("turn/end", j(`{"turn":1,"reason":{"kind":"completed"}}`)), mEvent("session/end-seed", sf.NewObject())}))
			output, err := restoreRows(emptyKnownCatalog, sf.NewObject("type", "session", "version", version, "id", "identity", "createdAt", 1, "delegationDepth", 0, "seedLength", 8), strictCurrent, source...)
			expectNoError(t, err)
			if output.InheritedEventCount != 8 {
				t.Fatal(output.InheritedEventCount)
			}
			if n := len(filterEvents(output.Events, ofType("assistant/chunk"))); n != 0 {
				t.Fatal(n)
			}
			if n := len(systemsOf(output)); n != 2 {
				t.Fatal(n)
			}
			if num(last(output.Events).At("seq")) != float64(output.InheritedEventCount) {
				t.Fatal(last(output.Events).At("seq"))
			}
		})
	}

	for _, version := range []int{0, 1, 2} {
		t.Run("restores seeded V"+sf.FormatNumber(float64(version))+" through physical codecs and every adjacent stage", func(t *testing.T) {
			endSeed := sf.NewObject()
			if version == 2 {
				endSeed = j(`{"inherited":true}`).(*sf.Object)
			}
			source := denseEvents(concat(mOpening(), []sf.Event{mEvent("user/message", mUser(), "append"), mEvent("request/header", mRequest("seed")), mEvent("step/end", j(`{"turn":1,"step":1}`)), mEvent("turn/end", j(`{"turn":1,"reason":{"kind":"completed"}}`)), mEvent("session/end-seed", endSeed)}))
			var physicalHeader *sf.Object
			if version == 2 {
				physicalHeader = physical(header.With("version", version, "isSeeded", true))
			} else {
				physicalHeader = sf.NewObject("type", "session", "version", version, "id", "identity", "createdAt", 1, "delegationDepth", 0, "seedLength", 6)
			}
			output, err := restoreRows(emptyKnownCatalog, physicalHeader, strictCurrent, source...)
			expectNoError(t, err)
			if output.InheritedEventCount != 8 {
				t.Fatal(output.InheritedEventCount)
			}
			expectEqual(t, mRequests(output.Events, 3), mRequests(source, 2))
		})
	}

	for _, bad := range []sf.Event{
		mEvent("external/opaque", j(`{"seq":1}`)),
		mEvent("external/opaque", sf.NewObject()).With("ignorable", true),
		mEvent("request/header", mRequest().With("futureRef", 0)),
		mEvent("user/message", mUser().With("source", j(`{"kind":"future","seq":0}`)), "append"),
	} {
		t.Run("rejects unaudited payloads "+sf.Stringify(bad), func(t *testing.T) {
			_, err := mMigrate(concat(mOpening(), []sf.Event{bad})...)
			expectError(t, err, `unclassified|unexpected`)
		})
	}

	t.Run("rejects invalid references, future generation claims, and unclassified message content", func(t *testing.T) {
		_, err := mMigrate(concat(mOpening(), []sf.Event{mEvent("user/message", mUser(), "append").With("sourceEventSeqs", sf.Arr(99))})...)
		expectError(t, err, `earlier`)
		_, err = mMigrate(concat(mOpening(), []sf.Event{mEvent("system/message", sf.NewObject())})...)
		expectError(t, err, `unclassified`)
		_, err = mMigrate(concat(mOpening(), []sf.Event{mEvent("session-log-deepseek/delivery-accepted", j(`{"sessionId":"identity","throughSeq":1,"sessionFormatVersion":3}`))})...)
		expectError(t, err, `format v3|between`)
		_, err = mMigrate(concat(mOpening(), []sf.Event{mEvent("user/message", mUser().With("content", j(`[{"type":"future-block","seq":1}]`)), "append")})...)
		expectError(t, err, `unclassified message content`)
	})

	t.Run("migrates audited agent relay sources and file blocks verbatim, refusing unclassified members", func(t *testing.T) {
		source := o(`{"kind":"agent-message","form":"relay","senderSessionId":"other-session"}`)
		attachment := o(`{"attachmentId":"sha256:content","name":"poem.txt","bytes":16}`)
		message := mUser("relay").With("source", source, "content", []sf.Value{sf.NewObject("type", "file", "attachment", attachment)})
		inbox := mEvent("agent/inbox/spliced", sf.NewObject("target", "next-turn", "start", 0, "inserted", []sf.Value{message}))
		output := mustMigrate(t, concat([]sf.Event{inbox}, mOpening(), []sf.Event{mEvent("user/message", message, "append")})...)
		expectEqual(t, output.Events[0].At("data"), inbox.At("data"))
		expectEqual(t, last(output.Events).At("data"), message)
		for _, bad := range []*sf.Object{
			message.With("source", source.With("sourceEventSeq", 0)),
			message.With("source", source.With("form", "notice")),
			message.With("content", []sf.Value{sf.NewObject("type", "file", "attachment", attachment.With("seq", 0))}),
			message.With("content", []sf.Value{sf.NewObject("type", "file", "attachment", attachment.With("bytes", -1))}),
		} {
			_, err := mMigrate(concat(mOpening(), []sf.Event{mEvent("user/message", bad, "append")})...)
			expectAnyError(t, err)
		}
	})

	for _, version := range []int{0, 1, 2} {
		t.Run("restores log-only failed attempts from V"+sf.FormatNumber(float64(version))+" without invoking the V0 event inventory", func(t *testing.T) {
			stream := j(`[{"type":"finish","reason":{"kind":"error","error":{"name":"ProviderError","message":"failed"}}}]`).([]sf.Value)
			attempts := []sf.Event{mEvent("assistant/chunk", sf.NewObject("turn", 1, "step", 1, "chunk", stream[0]))}
			physicalHeader := sf.NewObject("type", "session", "version", version, "id", "identity", "createdAt", 1, "delegationDepth", 0)
			if version == 2 {
				attempts = []sf.Event{mEvent("assistant/attempt", sf.NewObject("turn", 1, "step", 1, "stream", stream))}
				physicalHeader = physical(header)
			}
			output, err := restoreRows(emptyKnownCatalog, physicalHeader, strictCurrent, denseEvents(concat(mOpening(), attempts))...)
			expectNoError(t, err)
			if typ := eventType(last(output.Events)); typ != "assistant/attempt" {
				t.Fatal(typ)
			}
		})
	}

	t.Run("rejects malformed V2 attempts and unaudited attempt fields", func(t *testing.T) {
		for _, d := range []string{`{"turn":0,"step":1,"stream":[]}`, `{"turn":1,"step":1,"stream":null}`, `{"turn":1,"step":1,"stream":[],"seqRef":0}`} {
			_, err := mMigrate(concat(mOpening(), []sf.Event{mEvent("assistant/attempt", j(d))})...)
			expectAnyError(t, err)
		}
	})

	t.Run("preserves message feedback identities and rejects unaudited feedback fields", func(t *testing.T) {
		feedback := mEvent("feedback/message-put", j(`{"sessionId":"other","item":{"messageId":"unchanged","rating":"positive","version":"opaque","createdAt":1,"updatedAt":2}}`))
		expectEqual(t, last(mustMigrate(t, concat(mOpening(), []sf.Event{feedback})...).Events).At("data"), feedback.At("data"))
		_, err := mMigrate(concat(mOpening(), []sf.Event{feedback.With("data", data(feedback).With("seq", 2))})...)
		expectError(t, err, `unexpected`)
	})
}

func TestNativeV3CodecAndRestorer(t *testing.T) {
	header := o(mHeader)
	t.Run("round-trips system messages and empty heads, returning no projected user-message substitutes", func(t *testing.T) {
		target := mustMigrate(t, concat(mOpening(), []sf.Event{mEvent("request/header", mRequest("system"))})...)
		output, err := reopenV3(emptyKnownCatalog, &sf.Artifact{Header: target.Header, InheritedEventCount: 0, Events: target.Events}, strictCurrent)
		expectNoError(t, err)
		expectArtifactEqual(t, output, target)
		expectRestoredSame(t, target)
		if n := len(filterEvents(target.Events, ofType("user/message"))); n != 0 {
			t.Fatal(n)
		}
	})

	t.Run("rejects retired header.system on encode, decode, and logical restore", func(t *testing.T) {
		bad := mEvent("request/header", mRequest("retired")).With("seq", 2)
		_, err := ReleasedV3SessionFormatCodec.EncodeEvent(bad)
		expectError(t, err, `header.system`)
		decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physical(header.With("version", 3)), sf.RecoveryStrict)
		expectNoError(t, err)
		context := &sf.EventCollector{}
		for _, e := range denseEvents(mOpening()) {
			expectNoError(t, decoder.DecodeRow(e, context))
		}
		expectError(t, decoder.DecodeRow(bad, context), `header.system`)
		_, err = RestoreReleasedV3Artifact(&sf.Artifact{Header: header.With("version", 3), InheritedEventCount: 0, Events: concat(denseEvents(mOpening()), []sf.Event{bad})}, noKnown())
		expectError(t, err, `header.system`)
	})

	t.Run("rejects malformed native system payloads and foreign payload members", func(t *testing.T) {
		target := mustMigrate(t, mOpening()...)
		system := target.Events[2]
		d := data(system)
		message := d.At("message").(*sf.Object)
		for _, bad := range []sf.Event{
			system.With("data", d.With("extra", 0)),
			system.With("data", d.With("message", message.With("role", "user"))),
			system.With("data", d.With("message", message.With("source", j(`{"kind":"user"}`)))),
			system.With("data", d.With("message", message.With("content", j(`[{"type":"text","text":12}]`)))),
			system.With("surfaceOp", j(`{"op":"replace","start":0,"end":1}`), "sourceEventSeqs", sf.Arr(0, 1)),
		} {
			_, err := RestoreReleasedV3Artifact(&sf.Artifact{Header: target.Header, InheritedEventCount: target.InheritedEventCount, Events: concat(target.Events[:2], []sf.Event{bad})}, noKnown())
			expectAnyError(t, err)
		}
		decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physical(header.With("version", 3)), sf.RecoveryRecoverable)
		expectNoError(t, err)
		collector := &sf.EventCollector{}
		for _, e := range denseEvents(mOpening()) {
			expectNoError(t, decoder.DecodeRow(e, collector))
		}
		expectNoError(t, decoder.DecodeRow(nil, collector))
		expectError(t, decoder.DecodeRow(mEvent("request/header", mRequest("retired")).With("seq", 2), collector), `header.system`)
	})

	t.Run("rejects system nodes outside the open step and mixed head replacements", func(t *testing.T) {
		target := mustMigrate(t, concat(mOpening(), []sf.Event{mEvent("user/message", mUser(), "append"), mEvent("request/header", mRequest("system"))})...)
		systems := systemsOf(target)
		swap := func(match sf.Event, replacement sf.Event) []sf.Event {
			out := make([]sf.Event, len(target.Events))
			for i, e := range target.Events {
				out[i] = e
				if e == match {
					out[i] = replacement
				}
			}
			return out
		}
		_, err := RestoreReleasedV3Artifact(&sf.Artifact{Header: target.Header, Events: swap(systems[0], systems[0].With("data", data(systems[0]).With("step", 2)))}, noKnown())
		expectError(t, err, `open step`)
		_, err = RestoreReleasedV3Artifact(&sf.Artifact{Header: target.Header, Events: swap(systems[1], systems[1].With("surfaceOp", j(`{"op":"replace","startSeq":2,"endSeq":3}`), "sourceEventSeqs", sf.Arr(2, 3)))}, noKnown())
		expectError(t, err, `exactly`)
	})

	t.Run("round-trips in-history system append, replacement, and compaction without shadowing the head", func(t *testing.T) {
		base := mustMigrate(t, concat(mOpening(), []sf.Event{mEvent("user/message", mUser(), "append")})...)
		system := findEvent(base.Events, ofType("system/message"))
		message := data(system).At("message").(*sf.Object)
		appendRow := system.With("seq", 4, "data", data(system).With("message", message.With("id", "tail", "source", j(`{"kind":"plugin","plugin":"context-plugin"}`), "content", j(`[{"type":"text","text":"tail context"},{"type":"reasoning","text":"retained content"}]`))))
		replace := system.With("seq", 5, "sourceEventSeqs", sf.Arr(4), "surfaceOp", j(`{"op":"replace","startSeq":4,"endSeq":4}`))
		prune := mEvent("compaction/prune", j(`{"shadowedRange":{"start":5,"end":5},"shadowedSeqs":[5],"shadowedTokenCount":0}`)).With("seq", 6)
		checkpoint := mEvent("user/message", mUser("checkpoint"), j(`{"op":"replace","startSeq":5,"endSeq":5}`)).With("sourceEventSeqs", sf.Arr(5), "seq", 7)
		artifact := &sf.Artifact{Header: base.Header, InheritedEventCount: base.InheritedEventCount, Events: concat(base.Events, []sf.Event{appendRow, replace, prune, checkpoint})}
		expectRestoredSame(t, artifact)
		reopened, err := reopenV3(emptyKnownCatalog, artifact, strictCurrent)
		expectNoError(t, err)
		expectArtifactEqual(t, reopened, artifact)
		protectedPrune := prune.With("data", j(`{"shadowedRange":{"start":2,"end":2},"shadowedSeqs":[2],"shadowedTokenCount":0}`))
		_, err = RestoreReleasedV3Artifact(&sf.Artifact{Header: base.Header, InheritedEventCount: base.InheritedEventCount, Events: concat(base.Events, []sf.Event{appendRow, replace, protectedPrune})}, noKnown())
		expectError(t, err, `protected`)
	})

	t.Run("keeps native ordinary payload and message-source extensions distinct from structural migration admission", func(t *testing.T) {
		target := mustMigrate(t, concat(mOpening(), []sf.Event{mEvent("user/message", mUser(), "append")})...)
		events := make([]sf.Event, len(target.Events))
		for i, e := range target.Events {
			events[i] = e
			if eventType(e) == "user/message" {
				events[i] = e.With("data", data(e).With("installedExtension", true, "source", j(`{"kind":"installed-source","revision":1}`)))
			}
		}
		native := &sf.Artifact{Header: target.Header, InheritedEventCount: target.InheritedEventCount, Events: events}
		expectRestoredSame(t, native)
		_, err := mMigrate(concat(mOpening(), []sf.Event{mEvent("user/message", mUser().With("installedExtension", true), "append")})...)
		expectError(t, err, `unexpected`)
	})

	t.Run("round-trips native header extensions while refusing them as unclassified V2 input", func(t *testing.T) {
		request := mRequest()
		d := request.With("header", request.At("header").(*sf.Object).With("messagePrefix", sf.Arr("current extension")))
		target := mustMigrate(t, mOpening()...)
		extended := mEvent("request/header", d).With("seq", len(target.Events))
		artifact := &sf.Artifact{Header: target.Header, InheritedEventCount: target.InheritedEventCount, Events: concat(target.Events, []sf.Event{extended})}
		reopened, err := reopenV3(emptyKnownCatalog, &sf.Artifact{Header: target.Header, InheritedEventCount: 0, Events: artifact.Events}, strictCurrent)
		expectNoError(t, err)
		expectArtifactEqual(t, reopened, artifact)
		_, err = mMigrate(concat(mOpening(), []sf.Event{mEvent("request/header", d)})...)
		expectError(t, err, `unexpected`)
		_, err = ReleasedV3SessionFormatCodec.EncodeEvent(extended.With("data", d.With("header", d.At("header").(*sf.Object).With("system", "retired"))))
		expectError(t, err, `header.system`)
	})

	t.Run("retains equal-generation ignorable events but rejects unknown required events", func(t *testing.T) {
		artifact := &sf.Artifact{Header: header.With("version", 3), InheritedEventCount: 0, Events: []sf.Event{mEvent("external/event", nil).With("ignorable", true)}}
		expectRestoredSame(t, artifact)
		_, err := RestoreReleasedV3Artifact(&sf.Artifact{Header: artifact.Header, Events: []sf.Event{mEvent("external/event", nil)}}, noKnown())
		expectError(t, err, `unknown event`)
	})

	for _, value := range []string{`null`, `[]`, `false`, `{"version":2}`} {
		t.Run("rejects non-v3 physical metadata "+value, func(t *testing.T) {
			_, err := ReleasedV3SessionFormatCodec.DecodeHeader(j(value))
			expectError(t, err, `format v3 physical`)
		})
	}
}

func TestComposedV3SystemAndPTCMigration(t *testing.T) {
	header := o(mHeader)
	message := func(plugin string, id ...string) *sf.Object {
		name := plugin
		if len(id) > 0 {
			name = id[0]
		}
		return mUser(name).With("source", sf.NewObject("kind", "plugin", "plugin", plugin))
	}
	dispatch := o(`{"rootCallId":"tools-code-mode:root","parentCallId":"tools-code-mode:root","subCallId":"tools-code-mode:child","name":"read","arguments":{"text":"tools-code-mode","type":"tool/code-dispatch"}}`)

	t.Run("renames PTC after system insertion and remaps local references without touching tool JSON or identities", func(t *testing.T) {
		input := denseEvents(concat(mOpening(), []sf.Event{
			mEvent("user/message", message("tools-code-mode", "tools-code-mode:message"), "append"),
			mEvent("request/header", mRequest("prompt")), mEvent("tool/code-dispatch-start", dispatch),
			mEvent("tool/code-dispatch", dispatch.With("isError", false, "content", j(`[{"type":"text","text":"tool/code-dispatch tools-code-mode"}]`))),
			mEvent("command/run", j(`{"commandId":"cmd","name":"test","source":{"kind":"user"}}`)),
			mEvent("command/done", j(`{"commandId":"cmd","kind":"success","sourceEventSeq":5}`)),
			mEvent("user/message", message("tools-ptc", "tools-ptc:message"), j(`{"op":"replace","start":2,"end":2}`)).With("sourceEventSeqs", sf.Arr(2, 5)),
			mEvent("request/header", mRequest()),
		}))
		before := jsonOf(input)
		output := mustMigrate(t, input...)
		expectEqual(t, findEvent(output.Events, ofType("tool/ptc-dispatch-start")).At("data"), dispatch)
		settle := findEvent(output.Events, ofType("tool/ptc-dispatch"))
		expectEqual(t, settle.At("data"), input[5].At("data"))
		expectMatch(t, findEvent(output.Events, ofType("command/done")).At("data"), sf.NewObject("sourceEventSeq", settle.At("seq")))
		users := filterEvents(output.Events, ofType("user/message"))
		expectEqual(t, users[0].At("data"), message("tools-ptc", "tools-code-mode:message"))
		expectEqual(t, users[1].At("data"), message("tools-ptc", "tools-ptc:message"))
		expectEqual(t, users[1].At("sourceEventSeqs"), []sf.Value{users[0].At("seq"), settle.At("seq")})
		expectEqual(t, mRequests(output.Events, 3), mRequests(input, 2))
		if jsonOf(input) != before {
			t.Fatal("input mutated")
		}
	})

	t.Run("renames exact attribution slots in inbox and title messages but not similar plugin labels or text", func(t *testing.T) {
		old := message("tools-code-mode")
		untouched := message("tools-code-mode-extra")
		input := concat([]sf.Event{mEvent("agent/inbox/spliced", sf.NewObject("target", "next-turn", "start", 0, "inserted", []sf.Value{old, untouched}))},
			mOpening(), []sf.Event{mEvent("user/message", mUser("human"), "append"),
				mEvent("session/title-llm-request", sf.NewObject("titleProvider", "mock", "messageSeqs", sf.Arr(3), "route", j(`{"provider":"mock","model":"mock"}`), "system", "tools-code-mode", "messages", []sf.Value{old, untouched}, "maxTokens", 10))})
		h := newMStage(t, nil, sf.UnknownCount)
		for _, e := range denseEvents(input) {
			expectNoError(t, h.value.TransformEvent(e, h.collector))
		}
		expectEqual(t, data(h.collector.Values[0]).At("inserted"), []sf.Value{message("tools-ptc", "tools-code-mode"), untouched})
		title := data(last(h.collector.Values))
		expectEqual(t, title.At("messages"), []sf.Value{message("tools-ptc", "tools-code-mode"), untouched})
		if title.At("system") != "tools-code-mode" {
			t.Fatal(title.At("system"))
		}
	})

	for _, kind := range []string{"decoded", "transformed"} {
		t.Run("refuses both required and ignorable reserved PTC tags in "+kind+" sources", func(t *testing.T) {
			for _, typ := range []string{"tool/ptc-dispatch-start", "tool/ptc-dispatch"} {
				for _, ignorable := range []bool{false, true} {
					value, err := SessionFormatV2ToV3.CreateStage(sf.MigrationStageInput{SourceHeader: header, TargetHeader: header.With("version", 3), SourceInheritedEventCount: sf.Count(0), SourceKind: kind})
					expectNoError(t, err)
					expectError(t, value.TransformEvent(mEvent(typ, nil), &sf.EventCollector{}), `unclassified`)
					e := mEvent(typ, nil)
					if ignorable {
						e.Set("ignorable", true)
					}
					_, err = mMigrate(e)
					expectError(t, err, `unclassified`)
				}
			}
		})
	}

	for _, typ := range []string{"tool/code-dispatch-start", "tool/code-dispatch"} {
		t.Run("refuses retired required "+typ+" after recoverable corruption", func(t *testing.T) {
			decoder, err := ReleasedV3SessionFormatCodec.CreateDecoder(physical(header.With("version", 3)), sf.RecoveryRecoverable)
			expectNoError(t, err)
			collector := &sf.EventCollector{}
			expectNoError(t, decoder.DecodeRow(nil, collector))
			expectError(t, decoder.DecodeRow(sf.NewObject("type", typ, "seq", 0, "time", 1, "data", nil), collector), `unknown event type`)
			_, err = ReleasedV3SessionFormatCodec.EncodeEvent(mEvent(typ, nil))
			expectError(t, err, `unknown event type`)
		})
	}
}

func TestV3PTCEventAdmissionAndRelationships(t *testing.T) {
	header := o(mHeader).With("version", 3)
	turn := o(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`)
	dispatch := o(`{"rootCallId":"tools-code-mode:root","parentCallId":"tools-code-mode:root","subCallId":"tools-code-mode:child","name":"read","arguments":{"path":"tools-code-mode","nested":[1,{"text":"tool/code-dispatch"}]}}`)
	start := sf.NewObject("type", "tool/ptc-dispatch-start", "seq", 1, "time", 2, "data", dispatch)
	settle := sf.NewObject("type", "tool/ptc-dispatch", "seq", 2, "time", 3, "data", dispatch.With("isError", false, "content", j(`[{"type":"text","text":"tools-code-mode"}]`)))
	artifact := func(events ...sf.Event) *sf.Artifact {
		return &sf.Artifact{Header: header, InheritedEventCount: 0, Events: events}
	}

	t.Run("validates a frozen complete PTC lifecycle and returns original names, IDs, and references", func(t *testing.T) {
		source := artifact(turn, start, settle, o(`{"type":"turn/end","seq":3,"time":4,"data":{"turn":1,"reason":{"kind":"completed"}}}`))
		before := jsonOf(source)
		restored, err := RestoreReleasedV3Artifact(source, set("tool/ptc-dispatch-start", "tool/ptc-dispatch"))
		expectSame(t, restored, err, source)
		for index, event := range source.Events {
			if restored.Events[index] != event {
				t.Fatal("event identity changed")
			}
		}
		if jsonOf(source) != before {
			t.Fatal("source mutated")
		}
	})

	t.Run("accepts an unfinished PTC start without requiring a fabricated settlement", func(t *testing.T) {
		expectRestoredSame(t, artifact(turn, start))
	})

	t.Run("rejects an orphan PTC settlement", func(t *testing.T) {
		_, err := RestoreReleasedV3Artifact(artifact(turn, settle.With("seq", 1)), noKnown())
		expectError(t, err, `no unique start`)
	})

	for _, override := range []string{`{"name":"other"}`, `{"arguments":{"path":"different"}}`, `{"subCallId":"other-child"}`, `{"parentCallId":"missing-parent"}`, `{"rootCallId":"different-root"}`} {
		t.Run("rejects a PTC settlement whose identity or input disagrees with its start: "+override, func(t *testing.T) {
			_, err := RestoreReleasedV3Artifact(artifact(turn, start, settle.With("data", data(settle).With(objectPairs(o(override))...))), noKnown())
			expectError(t, err, `does not match|no unique start|parentCallId|rootCallId`)
		})
	}

	for _, event := range []sf.Event{start, settle} {
		t.Run("rejects "+eventType(event)+" outside an open turn", func(t *testing.T) {
			_, err := RestoreReleasedV3Artifact(artifact(event.With("seq", 0)), noKnown())
			expectError(t, err, `outside an open turn`)
		})
	}

	t.Run("rejects duplicate PTC starts and settlements", func(t *testing.T) {
		_, err := RestoreReleasedV3Artifact(artifact(turn, start, start.With("seq", 2)), noKnown())
		expectError(t, err, `repeats subCallId`)
		_, err = RestoreReleasedV3Artifact(artifact(turn, start, settle, settle.With("seq", 3)), noKnown())
		expectError(t, err, `no unique start`)
	})

	for _, typ := range []string{"tool/code-dispatch-start", "tool/code-dispatch"} {
		t.Run("rejects required obsolete "+typ+" even when installed", func(t *testing.T) {
			_, err := RestoreReleasedV3Artifact(artifact(sf.NewObject("type", typ, "seq", 0, "time", 1, "data", nil)), set(typ))
			expectError(t, err, `format v3 contains unknown event type`)
		})
	}

	for _, typ := range []string{"tool/code-dispatch-start", "tool/code-dispatch", "external/future"} {
		t.Run("preserves ignorable "+typ+" as opaque data outside a turn", func(t *testing.T) {
			source := artifact(sf.NewObject("type", typ, "seq", 0, "time", -5, "ignorable", true, "data", j(`{"source":{"kind":"plugin","plugin":"tools-code-mode"},"invalidLifecycle":true,"content":["tool/code-dispatch"]}`)))
			expectRestoredSame(t, source)
			if eventType(source.Events[0]) != typ {
				t.Fatal("type changed")
			}
		})
	}

	t.Run("does not let an ignorable obsolete start satisfy a current PTC settlement", func(t *testing.T) {
		obsolete := start.With("type", "tool/code-dispatch-start", "ignorable", true)
		_, err := RestoreReleasedV3Artifact(artifact(turn, obsolete, settle), noKnown())
		expectError(t, err, `no unique start`)
	})
}
