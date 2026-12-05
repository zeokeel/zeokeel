// Port of DSH packages/session/session-format-v1-to-v2/tests/migration.spec.ts.

package sessionformatv1tov2

import (
	"iter"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
)

const assistantMessageJSON = `{"id":"assistant-1","role":"assistant","content":[{"type":"text","text":"hello"}],"source":{"kind":"model","provider":"mock","model":"mock"}}`
const userMessageJSON = `{"id":"user-1","role":"user","content":[{"type":"text","text":"question"}],"source":{"kind":"user"}}`

var migrationCatalog = func() sf.Catalog {
	c, err := sf.CreateSessionFormatCatalog(sf.CatalogOptions{
		ChainOptions: sf.ChainOptions{
			CurrentVersion: 2,
			Migrations:     []*sf.Migration{v0.SessionFormatV0ToV1, SessionFormatV1ToV2},
			RestoreCurrentHeader: func(header sf.Header) (sf.Header, error) {
				return header, AssertReleasedV2Header(header)
			},
		},
		Codecs:         []sf.Codec{v0.ReleasedV0SessionFormatCodec, v0.ReleasedV1SessionFormatCodec, ReleasedV2SessionFormatCodec},
		CurrentEncoder: ReleasedV2SessionFormatCodec,
		RestoreCurrent: func(a *sf.Artifact) (*sf.Artifact, error) {
			return a, AssertReleasedV2Artifact(a)
		},
		RestoreTransformedCurrent: func(a *sf.Artifact) (*sf.Artifact, error) {
			return a, AssertReleasedV2Artifact(a)
		},
	})
	if err != nil {
		panic(err)
	}
	return c
}()

func physicalV1Header(header *sf.Object, inherited int) *sf.Object {
	out := sf.NewObject("type", "session", "version", 1, "id", header.At("id"), "createdAt", header.At("createdAt"),
		"cwd", header.At("cwd"), "parentSession", header.At("parentSession"))
	if header.At("isSeeded") == true {
		out.Set("seedLength", inherited)
	}
	out.Set("origin", header.At("origin"))
	out.Set("delegationDepth", header.At("delegationDepth"))
	out.Set("agentPreset", header.At("agentPreset"))
	return out
}

func migrateV1ToV2(source *sf.Artifact) (*sf.Artifact, error) {
	restore, err := migrationCatalog.CreateRestore(physicalV1Header(source.Header, source.InheritedEventCount),
		sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: sf.ValidationCurrent})
	if err != nil {
		return nil, err
	}
	for _, row := range source.Events {
		if err := restore.DecodeRow(row); err != nil {
			return nil, err
		}
	}
	return restore.Finish()
}

func mustMigrate(t *testing.T, source *sf.Artifact) *sf.Artifact {
	t.Helper()
	out, err := migrateV1ToV2(source)
	expectNoError(t, err)
	return out
}

func v1Artifact(header string, inherited int, events ...sf.Event) *sf.Artifact {
	if events == nil {
		events = []sf.Event{}
	}
	return &sf.Artifact{Header: o(header), InheritedEventCount: inherited, Events: events}
}

func unseededV1(id string) string {
	return `{"version":1,"id":"` + id + `","createdAt":1,"isSeeded":false,"delegationDepth":0}`
}

type harness struct {
	stage  sf.MigrationStage
	output *sf.EventCollector
}

func stageHarness(t *testing.T, id string, sourceCut int, seeded bool, kind string) harness {
	t.Helper()
	if id == "" {
		id = "stage"
	}
	if kind == "" {
		kind = "decoded"
	}
	header := sf.NewObject("version", 1, "id", id, "createdAt", 1)
	if seeded {
		header.Set("parentSession", "parent")
	}
	header.Set("isSeeded", seeded)
	header.Set("delegationDepth", 0)
	target, err := SessionFormatV1ToV2.MigrateHeader(header)
	expectNoError(t, err)
	stage, err := SessionFormatV1ToV2.CreateStage(sf.MigrationStageInput{
		SourceHeader: header, TargetHeader: target, SourceInheritedEventCount: sf.Count(sourceCut), SourceKind: kind,
	})
	expectNoError(t, err)
	return harness{stage: stage, output: &sf.EventCollector{}}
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

func packedRun(firstSeq, eventCount, turn, step, lastTime int, stream string) sf.EventRun {
	if eventCount == 0 {
		eventCount = 1
	}
	if turn == 0 {
		turn = 1
	}
	if step == 0 {
		step = 1
	}
	return &v0.ReleasedAssistantChunkRun{
		First: firstSeq, Count: eventCount, Turn: turn, Step: step,
		LastSeq: firstSeq + eventCount - 1, LastTime: lastTime, Stream: o(stream),
	}
}

func streamLen(t *testing.T, event sf.Event) int {
	t.Helper()
	stream, _ := sf.AsArray(event.At("data").(*sf.Object).At("stream"))
	return len(stream)
}

func TestSessionFormatV1ToV2(t *testing.T) {
	message := assistantMessageJSON
	t.Run("migrates one exact released-v1 header without reading events", func(t *testing.T) {
		header := o(unseededV1("header-only"))
		got, err := SessionFormatV1ToV2.MigrateHeader(header)
		expectNoError(t, err)
		expectEqual(t, got, header.With("version", 2))
		_, err = SessionFormatV1ToV2.MigrateHeader(header.With("version", 0))
		expectError(t, err, `v1 header`)
	})

	t.Run("validates a directly decoded v1 source before transforming it", func(t *testing.T) {
		_, err := migrateV1ToV2(v1Artifact(unseededV1("source-validation"), 0, ev("external/post-v1", 0, 1, `null`)))
		expectError(t, err, `unknown event type`)
		_, err = migrateV1ToV2(v1Artifact(unseededV1("source-validation"), 0, ev("turn/start", 0, 1, `{"turn":1,"postReleaseMember":true}`)))
		expectError(t, err, `unexpected member`)
	})

	envelopes := []struct {
		name, candidate, expected string
	}{
		{"unexpected member", `{"type":"assistant/chunk","seq":0,"time":1,"data":{},"extra":true}`, `unexpected member extra`},
		{"missing member", `{"type":"assistant/chunk","seq":0,"time":1}`, `lacks required member data`},
		{"invalid ignorable marker", `{"type":"assistant/chunk","seq":0,"time":1,"data":{},"ignorable":false}`, `ignorable must be true`},
	}
	for _, c := range envelopes {
		t.Run("refuses an Assistant chunk envelope with an "+c.name, func(t *testing.T) {
			h := stageHarness(t, "", 0, false, "transformed")
			expectError(t, h.stage.TransformEvent(o(c.candidate), h.output), c.expected)
		})
	}

	t.Run("checks own-generation delivery markers but accepts inherited markers", func(t *testing.T) {
		marker := func(sessionID string) *sf.Object {
			return sf.NewObject("type", "session-log-deepseek/delivery-accepted", "seq", 1, "time", 2,
				"data", sf.NewObject("sessionId", sessionID, "throughSeq", 0, "sessionFormatVersion", 1))
		}
		own := stageHarness(t, "child", 0, false, "")
		expectError(t, own.stage.TransformEvent(marker("other"), own.output), `wrong Session`)
		inherited := stageHarness(t, "child", 2, true, "")
		expectNoError(t, inherited.stage.TransformEvent(marker("parent"), inherited.output))
		expectEqual(t, eventsValue(inherited.output.Values), []sf.Value{marker("parent").With("seq", 0)})
	})

	t.Run("expands generic runs and refuses a packed run split by the inherited cut", func(t *testing.T) {
		generic := stageHarness(t, "", 0, false, "transformed")
		retained := ev("feedback/record", 0, 1, `{"text":"retained"}`)
		expectNoError(t, generic.stage.TransformRun(&testRun{runType: "test-run", count: 1, events: []sf.Event{retained}}, generic.output))
		expectEqual(t, eventsValue(generic.output.Values), []sf.Value{retained})

		split := stageHarness(t, "", 1, true, "")
		expectError(t, split.stage.TransformRun(packedRun(0, 2, 0, 0, 2,
			`{"type":"text-chunks","time0":1,"index":0,"dt":[1],"texts":["a","b"]}`), split.output), `splits one Assistant attempt`)
	})

	t.Run("coalesces adjacent packed text and tool-call runs without expanding them", func(t *testing.T) {
		text := stageHarness(t, "", 0, false, "")
		expectNoError(t, text.stage.TransformRun(packedRun(0, 1, 0, 0, 1, `{"type":"text-chunks","time0":1,"index":0,"dt":[],"texts":["a"]}`), text.output))
		expectNoError(t, text.stage.TransformRun(packedRun(1, 2, 0, 0, 4, `{"type":"text-chunks","time0":3,"index":0,"dt":[1],"texts":["b","c"]}`), text.output))
		_, err := text.stage.Finish(text.output)
		expectNoError(t, err)
		expectMatch(t, text.output.Values[0].At("data"), j(`{"stream":[{"type":"text-chunks","time0":1,"index":0,"dt":[2,1],"texts":["a","b","c"]}]}`))

		tool := stageHarness(t, "", 0, false, "")
		expectNoError(t, tool.stage.TransformEvent(ev("assistant/chunk", 0, 1,
			`{"turn":1,"step":1,"chunk":{"type":"tool-call-delta","index":0,"id":"call","name":"read","argumentsDelta":"{"}}`), tool.output))
		expectNoError(t, tool.stage.TransformRun(packedRun(1, 2, 0, 0, 3,
			`{"type":"tool-call-chunks","time0":2,"index":0,"id":"call","name":"read","dt":[1],"args":["}","!"]}`), tool.output))
		_, err = tool.stage.Finish(tool.output)
		expectNoError(t, err)
		expectMatch(t, tool.output.Values[0].At("data"), j(`{"stream":[{"type":"tool-call-chunks","time0":1,"index":0,"id":"call","name":"read","dt":[1,1],"args":["{","}","!"]}]}`))
		if got := sf.Stringify(tool.output.Values[0].At("data").(*sf.Object).At("stream")); got != `[{"type":"tool-call-chunks","time0":1,"index":0,"dt":[1,1],"id":"call","name":"read","args":["{","}","!"]}]` {
			t.Fatal("stream key order: " + got)
		}
	})

	t.Run("keeps incompatible packed records and attempt groups separate", func(t *testing.T) {
		type next struct {
			index      int
			id, name   string
			time0      int
			minFirst   bool
			lastTime   int
			firstTime0 int
		}
		const maxSafe = 9007199254740991
		mismatched := []next{
			{index: 1, id: "call", name: "read", time0: 2},
			{index: 0, id: "other", name: "read", time0: 2},
			{index: 0, id: "call", name: "write", time0: 2},
			{index: 0, id: "call", name: "read", time0: maxSafe, minFirst: true},
		}
		for _, n := range mismatched {
			current := stageHarness(t, "", 0, false, "")
			firstTime := 1
			if n.minFirst {
				firstTime = -maxSafe
			}
			first := sf.NewObject("type", "tool-call-chunks", "time0", firstTime, "index", 0, "id", "call", "name", "read", "dt", []sf.Value{}, "args", sf.Arr("a"))
			expectNoError(t, current.stage.TransformRun(&v0.ReleasedAssistantChunkRun{First: 0, Count: 1, Turn: 1, Step: 1, LastSeq: 0, LastTime: firstTime, Stream: first}, current.output))
			second := sf.NewObject("type", "tool-call-chunks", "time0", n.time0, "index", n.index, "id", n.id, "name", n.name, "dt", []sf.Value{}, "args", sf.Arr("b"))
			expectNoError(t, current.stage.TransformRun(&v0.ReleasedAssistantChunkRun{First: 1, Count: 1, Turn: 1, Step: 1, LastSeq: 1, LastTime: n.time0, Stream: second}, current.output))
			_, err := current.stage.Finish(current.output)
			expectNoError(t, err)
			if streamLen(t, current.output.Values[0]) != 2 {
				t.Fatalf("records merged for %+v", n)
			}
		}

		groups := stageHarness(t, "", 0, false, "")
		expectNoError(t, groups.stage.TransformRun(packedRun(0, 1, 0, 0, 1, `{"type":"text-chunks","time0":1,"index":0,"dt":[],"texts":["a"]}`), groups.output))
		expectNoError(t, groups.stage.TransformRun(packedRun(1, 1, 0, 2, 2, `{"type":"text-chunks","time0":2,"index":0,"dt":[],"texts":["b"]}`), groups.output))
		_, err := groups.stage.Finish(groups.output)
		expectNoError(t, err)
		if len(groups.output.Values) != 2 {
			t.Fatal(len(groups.output.Values))
		}
	})

	t.Run("copies incompatible accumulator records behind an owned packed prefix", func(t *testing.T) {
		text := stageHarness(t, "", 0, false, "")
		expectNoError(t, text.stage.TransformRun(packedRun(0, 1, 0, 0, 1, `{"type":"text-chunks","time0":1,"index":0,"dt":[],"texts":["packed"]}`), text.output))
		expectNoError(t, text.stage.TransformEvent(ev("assistant/chunk", 1, 2, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":1,"text":"a"}}`), text.output))
		expectNoError(t, text.stage.TransformEvent(ev("assistant/chunk", 2, 3, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":1,"text":"b"}}`), text.output))
		expectNoError(t, text.stage.TransformRun(packedRun(3, 1, 0, 0, 4, `{"type":"reasoning-chunks","time0":4,"index":0,"dt":[],"texts":["flush"]}`), text.output))
		_, err := text.stage.Finish(text.output)
		expectNoError(t, err)
		if streamLen(t, text.output.Values[0]) != 3 {
			t.Fatal("text stream length")
		}

		tool := stageHarness(t, "", 0, false, "")
		expectNoError(t, tool.stage.TransformRun(packedRun(0, 1, 0, 0, 1, `{"type":"tool-call-chunks","time0":1,"index":0,"id":"call","dt":[],"args":["a"]}`), tool.output))
		expectNoError(t, tool.stage.TransformEvent(ev("assistant/chunk", 1, 2, `{"turn":1,"step":1,"chunk":{"type":"tool-call-delta","index":0,"id":"other","argumentsDelta":"b"}}`), tool.output))
		expectNoError(t, tool.stage.TransformRun(packedRun(2, 1, 0, 0, 3, `{"type":"text-chunks","time0":3,"index":0,"dt":[],"texts":["flush"]}`), tool.output))
		_, err = tool.stage.Finish(tool.output)
		expectNoError(t, err)
		if streamLen(t, tool.output.Values[0]) != 3 {
			t.Fatal("tool stream length")
		}
	})

	t.Run("separates a terminal packed successor and a message from another attempt", func(t *testing.T) {
		terminal := stageHarness(t, "", 0, false, "")
		expectNoError(t, terminal.stage.TransformEvent(ev("assistant/chunk", 0, 1, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`), terminal.output))
		expectNoError(t, terminal.stage.TransformRun(packedRun(1, 1, 0, 0, 2, `{"type":"text-chunks","time0":2,"index":0,"dt":[],"texts":["next"]}`), terminal.output))
		_, err := terminal.stage.Finish(terminal.output)
		expectNoError(t, err)
		if len(terminal.output.Values) != 2 {
			t.Fatal(len(terminal.output.Values))
		}

		mismatch := stageHarness(t, "", 0, false, "")
		expectNoError(t, mismatch.stage.TransformEvent(ev("assistant/chunk", 0, 1, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"partial"}}`), mismatch.output))
		expectNoError(t, mismatch.stage.TransformEvent(ev("assistant/message", 1, 2, `{"turn":2,"step":1,"message":`+message+`}`).With("surfaceOp", "append"), mismatch.output))
		if len(mismatch.output.Values) != 2 {
			t.Fatal(len(mismatch.output.Values))
		}
	})

	t.Run("settles incremental attempts and rejects ambiguous streamed input", func(t *testing.T) {
		header := unseededV1("streaming")
		chunk := func(seq int, value string, turn int) *sf.Object {
			c := `{"type":"finish","reason":{"kind":"stop"}}`
			if value != "" {
				c = `{"type":"text-delta","index":0,"text":` + sf.Stringify(value) + `}`
			}
			return ev("assistant/chunk", seq, seq+1, `{"turn":`+sf.FormatNumber(float64(turn))+`,"step":1,"chunk":`+c+`}`)
		}
		assistant := func(seq, turn int, sources []sf.Value) *sf.Object {
			e := ev("assistant/message", seq, seq+1, `{"turn":`+sf.FormatNumber(float64(turn))+`,"step":1,"message":`+message+`}`)
			if sources != nil {
				e.Set("sourceEventSeqs", sources)
			}
			e.Set("surfaceOp", "append")
			return e
		}
		restarted := mustMigrate(t, v1Artifact(header, 0,
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("step/start", 1, 2, `{"turn":1,"step":1}`),
			chunk(2, "first", 1),
			chunk(3, "", 1),
			chunk(4, "second", 1),
			ev("step/end", 5, 6, `{"turn":1,"step":1}`),
			ev("turn/end", 6, 7, `{"turn":1,"reason":{"kind":"completed"}}`),
		))
		attempts := 0
		for _, e := range restarted.Events {
			if sf.EventType(e) == "assistant/attempt" {
				attempts++
			}
		}
		if attempts != 2 {
			t.Fatal(attempts)
		}
		_, err := migrateV1ToV2(v1Artifact(header, 0, chunk(0, "partial", 1), assistant(1, 1, nil)))
		expectError(t, err, `does not cite`)
		_, err = migrateV1ToV2(v1Artifact(header, 0, chunk(0, "partial", 1), assistant(1, 1, sf.Arr(1))))
		expectError(t, err, `complete ordered attempt`)
		_, err = migrateV1ToV2(v1Artifact(header, 0, ev("external/unknown", 0, 1, `null`)))
		expectError(t, err, `unknown event type`)

		seeded := `{"version":1,"id":"streaming","createdAt":1,"parentSession":"parent","isSeeded":true,"delegationDepth":0}`
		out := mustMigrate(t, v1Artifact(seeded, 0))
		expectEqual(t, eventsValue(out.Events), []sf.Value{j(`{"type":"session/end-seed","seq":0,"time":1,"data":{"inherited":true}}`)})
		out = mustMigrate(t, v1Artifact(seeded, 0, ev("turn/start", 0, 2, `{"turn":1}`)))
		expectEqual(t, out.Events[0], j(`{"type":"session/end-seed","seq":0,"time":2,"data":{"inherited":true}}`))
		_, err = migrateV1ToV2(v1Artifact(seeded, 1, chunk(0, "partial", 1), assistant(1, 1, sf.Arr(0))))
		expectError(t, err, `splits one Assistant attempt`)
	})

	t.Run("splits a legacy goal mutation from its preserved model-visible message", func(t *testing.T) {
		change := `{"kind":"goal/change","version":1,"operation":"create","goal":{"id":"goal-1","revision":1,"objective":"finish","phase":"active","maxGoalRounds":2},"roundsStarted":0,"createdAt":1,"updatedAt":1}`
		payload := `{"goal":{"id":"goal-1","revision":1,"objective":"finish","phase":"active","maxGoalRounds":2},"roundsStarted":0,"createdAt":1,"updatedAt":1}`
		text := sf.Stringify("<goal_state>" + payload + "</goal_state>")
		source := v1Artifact(unseededV1("legacy-goal"), 0,
			ev("user/message", 0, 1, `{"id":"goal-message","role":"user","content":[{"type":"text","text":`+text+`}],"source":{"kind":"goal","goalId":"goal-1","revision":1,"round":0,"change":`+change+`}}`).With("surfaceOp", "append"))
		out := mustMigrate(t, source)
		expectMatch(t, eventsValue(out.Events), j(`[{"type":"goal/change","seq":0,"data":`+change+`},{"type":"user/message","seq":1,"data":{"source":{"kind":"plugin","plugin":"goal"}}}]`))
	})

	t.Run("closes the prior turn for the bounded legacy next-turn resume pattern", func(t *testing.T) {
		events := []sf.Event{
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("step/start", 1, 2, `{"turn":1,"step":1}`),
			ev("step/end", 2, 3, `{"turn":1,"step":1}`),
			ev("agent/inbox/spliced", 3, 4, `{"target":"next-turn","start":0,"inserted":[`+userMessageJSON+`]}`),
			ev("turn/start", 4, 5, `{"turn":2}`),
			ev("turn/end", 5, 6, `{"turn":2,"reason":{"kind":"completed"}}`),
		}
		migrated := mustMigrate(t, v1Artifact(unseededV1("legacy-turn"), 0, events...))
		types := []sf.Value{}
		for _, e := range migrated.Events {
			types = append(types, sf.EventType(e))
		}
		expectEqual(t, types, j(`["turn/start","step/start","step/end","agent/inbox/spliced","turn/end","turn/start","turn/end"]`))
		expectMatch(t, migrated.Events[4], j(`{"data":{"turn":1,"reason":{"kind":"interrupted"}}}`))

		invalid := append([]sf.Event{}, events...)
		invalid[3] = ev("agent/inbox/spliced", 3, 4, `{"target":"next-turn","start":0,"inserted":[]}`)
		_, err := migrateV1ToV2(v1Artifact(unseededV1("legacy-turn"), 0, invalid...))
		expectError(t, err, `turn/start 2`)
	})

	t.Run("embeds an interleaved successful stream and densely remaps survivors", func(t *testing.T) {
		source := v1Artifact(unseededV1("v1-success"), 0,
			ev("turn/start", 0, 100, `{"turn":1}`),
			ev("step/start", 1, 101, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 110, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
			ev("feedback/record", 3, 111, `{"text":"interleaved"}`),
			ev("assistant/chunk", 4, 120, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("assistant/message", 5, 121, `{"turn":1,"step":1,"message":`+message+`}`).With("sourceEventSeqs", sf.Arr(2, 4), "surfaceOp", "append"),
			ev("step/end", 6, 122, `{"turn":1,"step":1}`),
			ev("turn/end", 7, 123, `{"turn":1,"reason":{"kind":"completed"}}`),
			ev("command/run", 8, 124, `{"commandId":"command-1","name":"inspect","source":{"kind":"user"}}`),
			ev("command/done", 9, 125, `{"commandId":"command-1","kind":"success","sourceEventSeq":5}`),
		)
		out := mustMigrate(t, source)
		want := []sf.Value{
			ev("turn/start", 0, 100, `{"turn":1}`),
			ev("step/start", 1, 101, `{"turn":1,"step":1}`),
			ev("feedback/record", 2, 111, `{"text":"interleaved"}`),
			ev("assistant/message", 3, 121, `{"turn":1,"step":1,"message":`+message+`,"stream":[{"type":"text-chunks","time0":110,"index":0,"dt":[],"texts":["hello"]},{"type":"chunk","time":120,"chunk":{"type":"finish","reason":{"kind":"stop"}}}]}`).With("surfaceOp", "append"),
			ev("step/end", 4, 122, `{"turn":1,"step":1}`),
			ev("turn/end", 5, 123, `{"turn":1,"reason":{"kind":"completed"}}`),
			ev("command/run", 6, 124, `{"commandId":"command-1","name":"inspect","source":{"kind":"user"}}`),
			ev("command/done", 7, 125, `{"commandId":"command-1","kind":"success","sourceEventSeq":3}`),
		}
		expectEqual(t, artifactValue(out), sf.NewObject("header", source.Header.With("version", 2), "inheritedEventCount", 0, "events", want))
		// Byte-level key order of the written image.
		if got, w := sf.Stringify(eventsValue(out.Events)), sf.Stringify(want); got != w {
			t.Fatalf("key order\n got %s\nwant %s", got, w)
		}
	})

	t.Run("retains a failed no-output attempt without fabricating a surface message", func(t *testing.T) {
		failure := `{"message":"provider failed","code":"PROVIDER_ERROR"}`
		source := v1Artifact(unseededV1("v1-failed"), 0,
			ev("turn/start", 0, 100, `{"turn":1}`),
			ev("step/start", 1, 101, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 110, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"partial"}}`),
			ev("assistant/chunk", 3, 120, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"error","failure":`+failure+`}}}`),
			ev("step/end", 4, 121, `{"turn":1,"step":1}`),
			ev("turn/end", 5, 122, `{"turn":1,"reason":{"kind":"error","error":`+failure+`}}`),
		)
		out := mustMigrate(t, source)
		want := []sf.Value{
			ev("turn/start", 0, 100, `{"turn":1}`),
			ev("step/start", 1, 101, `{"turn":1,"step":1}`),
			ev("assistant/attempt", 2, 120, `{"turn":1,"step":1,"stream":[{"type":"text-chunks","time0":110,"index":0,"dt":[],"texts":["partial"]},{"type":"chunk","time":120,"chunk":{"type":"finish","reason":{"kind":"error","failure":`+failure+`}}}]}`),
			ev("step/end", 3, 121, `{"turn":1,"step":1}`),
			ev("turn/end", 4, 122, `{"turn":1,"reason":{"kind":"error","error":`+failure+`}}`),
		}
		expectEqual(t, artifactValue(out), sf.NewObject("header", source.Header.With("version", 2), "inheritedEventCount", 0, "events", want))
		if got, w := sf.Stringify(eventsValue(out.Events)), sf.Stringify(want); got != w {
			t.Fatalf("key order\n got %s\nwant %s", got, w)
		}
	})

	t.Run("separates an unterminated failed prefix from a retried attempt in the same step", func(t *testing.T) {
		source := v1Artifact(unseededV1("v1-retry-prefix"), 0,
			ev("turn/start", 0, 100, `{"turn":1}`),
			ev("step/start", 1, 101, `{"turn":1,"step":1}`),
			ev("request/header", 2, 102, `{"header":{"config":{"provider":"mock","model":"mock"}},"reason":"initial"}`),
			ev("assistant/chunk", 3, 110, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"partial"}}`),
			ev("llm/retry", 4, 120, `{"retryId":"retry-1","turn":1,"step":1,"provider":"mock","mode":"normal","policyKey":"default","retry":1,"maxRetries":1,"delayMs":0,"failure":{"code":"SERVER","message":"retry"}}`),
			ev("llm/retry-started", 5, 121, `{"retryId":"retry-1","turn":1,"step":1,"retry":1}`),
			ev("assistant/chunk", 6, 130, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
			ev("assistant/chunk", 7, 140, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("assistant/message", 8, 141, `{"turn":1,"step":1,"message":`+message+`}`).With("sourceEventSeqs", sf.Arr(6, 7), "surfaceOp", "append"),
			ev("step/end", 9, 142, `{"turn":1,"step":1}`),
			ev("turn/end", 10, 143, `{"turn":1,"reason":{"kind":"completed"}}`),
		)
		out := mustMigrate(t, source)
		got := []sf.Value{}
		for _, e := range out.Events {
			if typ := sf.EventType(e); len(typ) > 10 && typ[:10] == "assistant/" {
				got = append(got, e)
			}
		}
		expectEqual(t, got, []sf.Value{
			ev("assistant/attempt", 3, 110, `{"turn":1,"step":1,"stream":[{"type":"text-chunks","time0":110,"index":0,"dt":[],"texts":["partial"]}]}`),
			ev("assistant/message", 6, 141, `{"turn":1,"step":1,"message":`+message+`,"stream":[{"type":"text-chunks","time0":130,"index":0,"dt":[],"texts":["hello"]},{"type":"chunk","time":140,"chunk":{"type":"finish","reason":{"kind":"stop"}}}]}`).With("surfaceOp", "append"),
		})
	})

	t.Run("moves and tags the seeded child marker after collapsing an inherited attempt", func(t *testing.T) {
		source := v1Artifact(`{"version":1,"id":"v1-seeded","createdAt":1,"parentSession":"parent","isSeeded":true,"delegationDepth":0}`, 7,
			ev("turn/start", 0, 100, `{"turn":1}`),
			ev("step/start", 1, 101, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 110, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
			ev("assistant/chunk", 3, 120, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("assistant/message", 4, 121, `{"turn":1,"step":1,"message":`+message+`}`).With("sourceEventSeqs", sf.Arr(2, 3), "surfaceOp", "append"),
			ev("step/end", 5, 122, `{"turn":1,"step":1}`),
			ev("turn/end", 6, 123, `{"turn":1,"reason":{"kind":"completed"}}`),
			ev("session/end-seed", 7, 124, `{}`),
		)
		out := mustMigrate(t, source)
		if out.InheritedEventCount != 5 {
			t.Fatal(out.InheritedEventCount)
		}
		expectEqual(t, out.Events[5], j(`{"type":"session/end-seed","seq":5,"time":124,"data":{"inherited":true}}`))
	})

	t.Run("inserts the tagged marker for an explicitly empty inherited seed", func(t *testing.T) {
		source := v1Artifact(`{"version":1,"id":"v1-empty-seed","createdAt":42,"parentSession":"parent","isSeeded":true,"delegationDepth":0}`, 0)
		out := mustMigrate(t, source)
		expectEqual(t, artifactValue(out), sf.NewObject("header", source.Header.With("version", 2), "inheritedEventCount", 0,
			"events", []sf.Value{j(`{"type":"session/end-seed","seq":0,"time":42,"data":{"inherited":true}}`)}))
	})

	t.Run("inserts a tagged marker after a retained non-empty inherited prefix", func(t *testing.T) {
		source := v1Artifact(`{"version":1,"id":"v1-retained-seed","createdAt":1,"parentSession":"parent","isSeeded":true,"delegationDepth":0}`, 1,
			ev("feedback/record", 0, 9, `{"text":"inherited"}`))
		out := mustMigrate(t, source)
		expectMatch(t, artifactValue(out), j(`{"inheritedEventCount":1,"events":[{"type":"feedback/record","seq":0},{"type":"session/end-seed","seq":1,"time":9,"data":{"inherited":true}}]}`))
	})

	t.Run("refuses a v1 message whose content disagrees with its cited stream", func(t *testing.T) {
		different := o(message).With("content", j(`[{"type":"text","text":"different"}]`))
		source := v1Artifact(unseededV1("v1-disagreement"), 0,
			ev("turn/start", 0, 100, `{"turn":1}`),
			ev("step/start", 1, 101, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 110, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"actual"}}`),
			ev("assistant/chunk", 3, 120, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("assistant/message", 4, 121, `{"turn":1,"step":1,"message":`+sf.Stringify(different)+`}`).With("sourceEventSeqs", sf.Arr(2, 3), "surfaceOp", "append"),
			ev("step/end", 5, 122, `{"turn":1,"step":1}`),
			ev("turn/end", 6, 123, `{"turn":1,"reason":{"kind":"completed"}}`),
		)
		_, err := migrateV1ToV2(source)
		expectError(t, err, `message content disagrees with its embedded stream`)
	})

	t.Run("refuses an undeclared reference into the last consumed chunk of a failed attempt", func(t *testing.T) {
		source := v1Artifact(unseededV1("v1-consumed-reference"), 0,
			ev("turn/start", 0, 100, `{"turn":1}`),
			ev("step/start", 1, 101, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 110, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"partial"}}`),
			ev("assistant/chunk", 3, 120, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"error","failure":{"code":"UNKNOWN","message":"failed"}}}}`),
			ev("step/end", 4, 121, `{"turn":1,"step":1}`),
			ev("turn/end", 5, 122, `{"turn":1,"reason":{"kind":"error","error":{"code":"UNKNOWN","message":"failed"}}}`),
			ev("command/run", 6, 123, `{"commandId":"command-1","name":"inspect","source":{"kind":"user"}}`),
			ev("command/done", 7, 124, `{"commandId":"command-1","kind":"success","sourceEventSeq":3}`),
		)
		_, err := migrateV1ToV2(source)
		expectError(t, err, `command/done 7 sourceEventSeq targets consumed assistant/chunk 3`)
	})

	t.Run("refuses an undeclared v1 event even when its envelope says ignorable", func(t *testing.T) {
		source := v1Artifact(unseededV1("v1-unknown"), 0, ev("external/info", 0, 100, `{"text":"unknown"}`).With("ignorable", true))
		_, err := migrateV1ToV2(source)
		expectError(t, err, `format v1 contains unknown event type "external/info" at seq 0`)
	})

	for _, sources := range [][]sf.Value{nil, {}} {
		name := "undefined"
		if sources != nil {
			name = ""
		}
		t.Run("retains a legacy message with sourceEventSeqs "+name+" as an empty embedded stream", func(t *testing.T) {
			msg := ev("assistant/message", 2, 3, `{"turn":1,"step":1,"message":`+message+`}`)
			if sources != nil {
				msg.Set("sourceEventSeqs", []sf.Value{})
			}
			msg.Set("surfaceOp", "append")
			source := v1Artifact(unseededV1("v1-legacy-"+name), 0,
				ev("turn/start", 0, 1, `{"turn":1}`),
				ev("step/start", 1, 2, `{"turn":1,"step":1}`),
				msg,
				ev("step/end", 3, 4, `{"turn":1,"step":1}`),
				ev("turn/end", 4, 5, `{"turn":1,"reason":{"kind":"completed"}}`),
			)
			out := mustMigrate(t, source)
			expectMatch(t, out.Events[2], j(`{"type":"assistant/message","data":{"stream":[]},"surfaceOp":"append"}`))
		})
	}

	t.Run("refuses missing, partial, or reordered source-event references for a present v1 attempt", func(t *testing.T) {
		build := func(sources []sf.Value) *sf.Artifact {
			msg := ev("assistant/message", 4, 5, `{"turn":1,"step":1,"message":`+message+`}`)
			if sources != nil {
				msg.Set("sourceEventSeqs", sources)
			}
			msg.Set("surfaceOp", "append")
			return v1Artifact(unseededV1("v1-source-event-references"), 0,
				ev("turn/start", 0, 1, `{"turn":1}`),
				ev("step/start", 1, 2, `{"turn":1,"step":1}`),
				ev("assistant/chunk", 2, 3, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
				ev("assistant/chunk", 3, 4, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
				msg,
				ev("step/end", 5, 6, `{"turn":1,"step":1}`),
				ev("turn/end", 6, 7, `{"turn":1,"reason":{"kind":"completed"}}`),
			)
		}
		_, err := migrateV1ToV2(build(nil))
		expectError(t, err, `does not cite`)
		_, err = migrateV1ToV2(build(sf.Arr(2)))
		expectError(t, err, `complete ordered attempt`)
		_, err = migrateV1ToV2(build(sf.Arr(3, 2)))
		expectError(t, err, `complete ordered attempt`)
	})

	finalValidation := []struct {
		name   string
		events []sf.Event
	}{
		{"a message after its attempt step has closed", []sf.Event{
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("step/start", 1, 2, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 3, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
			ev("assistant/chunk", 3, 4, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("step/end", 4, 5, `{"turn":1,"step":1}`),
			ev("assistant/message", 5, 6, `{"turn":1,"step":1,"message":`+message+`}`).With("surfaceOp", "append"),
			ev("turn/end", 6, 7, `{"turn":1,"reason":{"kind":"completed"}}`),
		}},
		{"a message that cites a different pending attempt", []sf.Event{
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("step/start", 1, 2, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 3, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
			ev("assistant/chunk", 3, 4, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("assistant/message", 4, 5, `{"turn":1,"step":2,"message":`+message+`}`).With("sourceEventSeqs", sf.Arr(2, 3), "surfaceOp", "append"),
			ev("step/end", 5, 6, `{"turn":1,"step":1}`),
			ev("turn/end", 6, 7, `{"turn":1,"reason":{"kind":"completed"}}`),
		}},
	}
	for _, c := range finalValidation {
		t.Run("rejects "+c.name+" during complete target validation", func(t *testing.T) {
			_, err := migrateV1ToV2(v1Artifact(unseededV1("v1-final-validation"), 0, c.events...))
			expectError(t, err, `does not match an open turn and step`)
		})
	}

	t.Run("refuses a lineage cut between members of one interleaved stream", func(t *testing.T) {
		source := v1Artifact(`{"version":1,"id":"v1-split-cut","createdAt":1,"parentSession":"parent","isSeeded":true,"delegationDepth":0}`, 3,
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("step/start", 1, 2, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 3, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
			ev("session/end-seed", 3, 4, `{}`),
			ev("assistant/chunk", 4, 5, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("assistant/message", 5, 6, `{"turn":1,"step":1,"message":`+message+`}`).With("sourceEventSeqs", sf.Arr(2, 4), "surfaceOp", "append"),
			ev("step/end", 6, 7, `{"turn":1,"step":1}`),
			ev("turn/end", 7, 8, `{"turn":1,"reason":{"kind":"completed"}}`),
		)
		_, err := migrateV1ToV2(source)
		expectError(t, err, `cut 3 splits one Assistant attempt`)
	})

	t.Run("refuses a lineage cut between a complete stream and its committed message", func(t *testing.T) {
		source := v1Artifact(`{"version":1,"id":"v1-message-split-cut","createdAt":1,"parentSession":"parent","isSeeded":true,"delegationDepth":0}`, 4,
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("step/start", 1, 2, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 3, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
			ev("assistant/chunk", 3, 4, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("session/end-seed", 4, 5, `{}`),
			ev("assistant/message", 5, 6, `{"turn":1,"step":1,"message":`+message+`}`).With("sourceEventSeqs", sf.Arr(2, 3), "surfaceOp", "append"),
			ev("step/end", 6, 7, `{"turn":1,"step":1}`),
			ev("turn/end", 7, 8, `{"turn":1,"reason":{"kind":"completed"}}`),
		)
		_, err := migrateV1ToV2(source)
		expectError(t, err, `cut 4 splits one Assistant attempt`)
	})

	t.Run("keeps referenced-session generation metadata frozen", func(t *testing.T) {
		reference := o(userMessageJSON).With("id", "reference", "source", j(`{"kind":"session-reference","form":"recall","version":1,"references":[{"sessionId":"source","label":"Source","capturedFormatVersion":1,"capturedThroughSeq":7,"compacted":false,"originalMessages":1,"retainedMessages":1,"omittedMessages":0,"omittedBytes":0,"truncated":false,"inputIndex":0}]}`))
		source := v1Artifact(unseededV1("v1-reference-generation"), 0, sf.NewObject("type", "user/message", "seq", 0, "time", 1, "data", reference, "surfaceOp", "append"))
		out := mustMigrate(t, source)
		expectEqual(t, out.Events[0].At("data"), reference)
	})

	t.Run("remaps surface, compaction, title, and optional command references explicitly", func(t *testing.T) {
		titleText := sf.Stringify("Generate the session title from this JSON array of human messages:\n" + `[{"seq":1,"text":"question"}]`)
		checkpoint := o(userMessageJSON).With("id", "checkpoint", "source", j(`{"kind":"plugin","plugin":"test"}`))
		source := v1Artifact(unseededV1("v1-reference-map"), 0,
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("user/message", 1, 2, userMessageJSON).With("surfaceOp", "append"),
			sf.NewObject("type", "user/message", "seq", 2, "time", 3, "data", checkpoint, "sourceEventSeqs", sf.Arr(1), "surfaceOp", j(`{"op":"replace","start":1,"end":1}`)),
			ev("step/start", 3, 4, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 4, 5, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
			ev("assistant/chunk", 5, 6, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("assistant/message", 6, 7, `{"turn":1,"step":1,"message":`+message+`}`).With("sourceEventSeqs", sf.Arr(4, 5), "surfaceOp", "append"),
			ev("step/end", 7, 8, `{"turn":1,"step":1}`),
			ev("compaction/prune", 8, 9, `{"shadowedRange":{"start":2,"end":2},"shadowedSeqs":[2],"shadowedTokenCount":1}`),
			ev("session/title", 9, 10, `{"title":"Question","messageSeqs":[1],"source":{"kind":"fallback"}}`),
			ev("session/title-llm-request", 10, 11, `{"titleProvider":"title-1","messageSeqs":[1],"route":{"provider":"mock","model":"mock"},"system":"title","messages":[{"id":"title-request","role":"user","content":[{"type":"text","text":`+titleText+`}],"source":{"kind":"plugin","plugin":"dsh-session-title-llm"}}],"maxTokens":20}`),
			ev("command/run", 11, 12, `{"commandId":"without-source","name":"inspect","source":{"kind":"user"}}`),
			ev("command/done", 12, 13, `{"commandId":"without-source","kind":"success"}`),
			ev("command/run", 13, 14, `{"commandId":"with-source","name":"inspect","source":{"kind":"user"}}`),
			ev("command/done", 14, 15, `{"commandId":"with-source","kind":"success","sourceEventSeq":8}`),
			ev("turn/end", 15, 16, `{"turn":1,"reason":{"kind":"completed"}}`),
		)
		out := mustMigrate(t, source)
		var prune sf.Value
		titles := 0
		dones := []sf.Value{}
		for _, e := range out.Events {
			switch sf.EventType(e) {
			case "compaction/prune":
				prune = e.At("data")
			case "session/title", "session/title-llm-request":
				if matchObject(e.At("data").(*sf.Object).At("messageSeqs"), sf.Arr(1)) {
					titles++
				}
			case "command/done":
				dones = append(dones, e.At("data"))
			}
		}
		expectMatch(t, prune, j(`{"shadowedRange":{"start":2,"end":2},"shadowedSeqs":[2]}`))
		if titles == 0 {
			t.Fatal("title references not remapped")
		}
		expectEqual(t, dones, j(`[{"commandId":"without-source","kind":"success"},{"commandId":"with-source","kind":"success","sourceEventSeq":6}]`))
		expectMatch(t, out.Events[2], j(`{"sourceEventSeqs":[1],"surfaceOp":{"op":"replace","start":1,"end":1}}`))
	})

	t.Run("preserves source-sequence text in a title request while remapping its references", func(t *testing.T) {
		framed := sf.Stringify("Generate the session title from this JSON array of human messages:\n" + `[{"seq":6,"text":"question"}]`)
		source := v1Artifact(unseededV1("v1-title-source-seq"), 0,
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("step/start", 1, 2, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 3, `{"turn":1,"step":1,"chunk":{"type":"text-delta","index":0,"text":"hello"}}`),
			ev("assistant/chunk", 3, 4, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"stop"}}}`),
			ev("assistant/message", 4, 5, `{"turn":1,"step":1,"message":`+message+`}`).With("sourceEventSeqs", sf.Arr(2, 3), "surfaceOp", "append"),
			ev("step/end", 5, 6, `{"turn":1,"step":1}`),
			ev("user/message", 6, 7, userMessageJSON).With("surfaceOp", "append"),
			ev("session/title-llm-request", 7, 8, `{"titleProvider":"title-1","messageSeqs":[6],"route":{"provider":"mock","model":"mock"},"system":"title","messages":[{"id":"title-request","role":"user","content":[{"type":"text","text":`+framed+`}],"source":{"kind":"plugin","plugin":"dsh-session-title-llm"}}],"maxTokens":20}`),
			ev("turn/end", 8, 9, `{"turn":1,"reason":{"kind":"completed"}}`),
		)
		out := mustMigrate(t, source)
		for _, e := range out.Events {
			if sf.EventType(e) == "session/title-llm-request" {
				expectMatch(t, e.At("data"), j(`{"messageSeqs":[4],"messages":[{"content":[{"text":`+framed+`}]}]}`))
				return
			}
		}
		t.Fatal("title request missing")
	})

	t.Run("remaps compaction summaries and closes prior-turn groups independently", func(t *testing.T) {
		compact := o(userMessageJSON).With("id", "compact", "source", j(`{"kind":"plugin","plugin":"compact","compactionId":"c"}`))
		source := v1Artifact(unseededV1("v1-summary-map"), 0,
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("user/message", 1, 2, userMessageJSON).With("surfaceOp", "append"),
			ev("compaction/start", 2, 3, `{"compactionId":"c","turn":1}`),
			ev("compaction/summary", 3, 4, `{"compactionId":"c","summary":[{"type":"text","text":"summary"}],"shadowedRange":{"start":1,"end":1},"shadowedSeqs":[1],"shadowedTokenCount":1,"provider":"mock","model":"mock"}`),
			sf.NewObject("type", "user/message", "seq", 4, "time", 5, "data", compact, "sourceEventSeqs", sf.Arr(1), "surfaceOp", j(`{"op":"replace","start":1,"end":1}`)),
			ev("compaction/end", 5, 6, `{"compactionId":"c","turn":1}`),
			ev("turn/end", 6, 7, `{"turn":1,"reason":{"kind":"completed"}}`),
			ev("turn/start", 7, 8, `{"turn":2}`),
			ev("step/start", 8, 9, `{"turn":2,"step":1}`),
			ev("step/end", 9, 10, `{"turn":2,"step":1}`),
			ev("turn/end", 10, 11, `{"turn":2,"reason":{"kind":"completed"}}`),
		)
		out := mustMigrate(t, source)
		expectMatch(t, out.Events[3].At("data"), j(`{"shadowedRange":{"start":1,"end":1},"shadowedSeqs":[1]}`))
	})

	t.Run("keeps attempt delimiters isolated across consecutive turns", func(t *testing.T) {
		failure := `{"code":"UNKNOWN","message":"failed"}`
		source := v1Artifact(unseededV1("v1-two-turn-attempts"), 0,
			ev("turn/start", 0, 1, `{"turn":1}`),
			ev("step/start", 1, 2, `{"turn":1,"step":1}`),
			ev("assistant/chunk", 2, 3, `{"turn":1,"step":1,"chunk":{"type":"finish","reason":{"kind":"error","failure":`+failure+`}}}`),
			ev("step/end", 3, 4, `{"turn":1,"step":1}`),
			ev("turn/end", 4, 5, `{"turn":1,"reason":{"kind":"error","error":`+failure+`}}`),
			ev("turn/start", 5, 6, `{"turn":2}`),
			ev("step/start", 6, 7, `{"turn":2,"step":1}`),
			ev("assistant/chunk", 7, 8, `{"turn":2,"step":1,"chunk":{"type":"finish","reason":{"kind":"error","failure":`+failure+`}}}`),
			ev("step/end", 8, 9, `{"turn":2,"step":1}`),
			ev("turn/end", 9, 10, `{"turn":2,"reason":{"kind":"error","error":`+failure+`}}`),
		)
		out := mustMigrate(t, source)
		attempts := 0
		for _, e := range out.Events {
			if sf.EventType(e) == "assistant/attempt" {
				attempts++
			}
		}
		if attempts != 2 {
			t.Fatal(attempts)
		}
	})
}
