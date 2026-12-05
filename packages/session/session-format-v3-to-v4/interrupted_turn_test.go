// Port of DSH packages/session/session-format-v3-to-v4/tests/interrupted-turn.spec.ts.
//
// Format-level assertions plus adoption into a detached @deepseek-ai/dsh-session
// Session (deriveMessages, image-offload projection).

package sessionformatv3tov4_test

import (
	"testing"

	imageoffload "github.com/zeokeel/zeokeel/packages/compaction/compaction-image-offload"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var (
	restartHeader = o(`{"type":"session","version":3,"id":"restart","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	restartNative = o(`{"version":4,"id":"restart","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
)

func restartUser(id string) *sf.Object {
	return sf.NewObject("id", id, "role", "user", "source", o(`{"kind":"user"}`), "content", sf.Arr(sf.NewObject("type", "text", "text", id)))
}

func restartSplice() *sf.Object {
	return sf.NewObject("type", "agent/inbox/spliced", "data", sf.NewObject("target", "next-turn", "inserted", sf.Arr(restartUser("next"))))
}

func restartStart(turn int) *sf.Object {
	return sf.NewObject("type", "turn/start", "data", sf.NewObject("turn", turn))
}

func restartEnd(turn int) *sf.Object {
	return sf.NewObject("type", "turn/end", "data", sf.NewObject("turn", turn, "reason", o(`{"kind":"completed"}`)))
}

func restartPrefix() []*sf.Object {
	return []*sf.Object{restartStart(1), row("step/start", `{"turn":1,"step":1}`), row("step/end", `{"turn":1,"step":1}`), restartSplice()}
}

func restartEvents(input []*sf.Object) []sf.Event {
	out := make([]sf.Event, len(input))
	for seq, event := range input {
		out[seq] = event.With("seq", seq, "time", seq+10)
	}
	return out
}

func restartRestore(input []sf.Event, physical *sf.Object) (*sf.Artifact, error) {
	if physical == nil {
		physical = restartHeader
	}
	return restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), physical, strictCurrent, eventsValue(input)...)
}

func TestV3InterruptedTurnMigration(t *testing.T) {
	prefix, start, end, splice := restartPrefix, restartStart, restartEnd, restartSplice

	t.Run("closes an interrupted turn at the next-turn restart and reopens the resulting V4 unchanged", func(t *testing.T) {
		source := restartEvents(rows(prefix(), start(2), end(2)))
		original := rt(eventsValue(source))
		artifact := must(restartRestore(source, nil))
		expected := concat(source[:4], []sf.Event{o(`{"type":"turn/end","seq":4,"time":14,"data":{"turn":1,"reason":{"kind":"interrupted"}}}`)}, shift(source[4:], 1))
		expectEqual(t, eventsValue(artifact.Events), eventsValue(expected))
		native := must(restoreRows(sessionFormatCatalog, restartHeader.With("version", 4), strictCurrent, eventsValue(artifact.Events)...))
		expectEqual(t, artifactValue(native), artifactValue(artifact))
		expectEqual(t, eventsValue(source), original)
		_, err := restartRestore(source, restartHeader.With("version", 4))
		expectErrorText(t, err, "turn/start does not open the expected turn")
	})

	t.Run("retains open tails and balanced turns, and repairs each independently evidenced restart", func(t *testing.T) {
		tail := restartEvents(prefix())
		expectEqual(t, eventsValue(must(restartRestore(tail, nil)).Events), eventsValue(tail))
		balanced := restartEvents(rows(prefix(), end(1), start(2), end(2)))
		expectEqual(t, eventsValue(must(restartRestore(balanced, nil)).Events), eventsValue(balanced))
		twice := must(restartRestore(restartEvents(rows(prefix(), start(2), splice(), start(3), end(3))), nil))
		var ends []sf.Value
		for seq, event := range twice.Events {
			if sf.EventType(event) == "turn/end" {
				ends = append(ends, event.At("data"))
			}
			if sf.EventSeq(event) != seq {
				t.Fatal("seq not dense")
			}
		}
		expectJSON(t, ends, `[{"turn":1,"reason":{"kind":"interrupted"}},{"turn":2,"reason":{"kind":"interrupted"}},{"turn":3,"reason":{"kind":"completed"}}]`)
	})

	for _, c := range []struct {
		name string
		rows []*sf.Object
	}{
		{"repeated turn", rows(prefix(), start(1))},
		{"skipped turn", rows(prefix(), start(3))},
		{"empty splice", rows(prefix()[:3], row("agent/inbox/spliced", `{"target":"next-turn","inserted":[]}`), start(2))},
		{"step splice", rows(prefix()[:3], sf.NewObject("type", "agent/inbox/spliced", "data", sf.NewObject("target", "next-step", "inserted", sf.Arr(restartUser("next")))), start(2))},
		{"nonadjacent splice", rows(prefix(), row("feedback/record", `{}`), start(2))},
		{"open step", rows(prefix()[:2], splice(), start(2))},
		{"unsettled compaction", rows(start(1), row("compaction/start", `{"compactionId":"c","turn":1}`), splice(), start(2))},
	} {
		t.Run("refuses "+c.name, func(t *testing.T) {
			_, err := restartRestore(restartEvents(c.rows), nil)
			expectAnyError(t, err)
		})
	}

	t.Run("remaps both sides of a restart through compaction, surface replacement, command completion, and titles", func(t *testing.T) {
		titleMessage := restartUser("captured seq 4").With("source", o(`{"kind":"dsh-session-title-llm"}`))
		userRow := func(message *sf.Object) *sf.Object {
			return sf.NewObject("type", "user/message", "data", message, "surfaceOp", "append")
		}
		source := restartEvents(rows(
			start(1), userRow(restartUser("before")), splice(), start(2),
			userRow(restartUser("after")),
			row("compaction/start", `{"compactionId":"c","turn":2}`),
			row("compaction/summary", `{"compactionId":"c","summary":[{"type":"text","text":"summary"}],"shadowedRange":{"start":1,"end":4},"shadowedSeqs":[1,4],"shadowedTokenCount":1,"provider":"mock","model":"mock"}`),
			userRow(restartUser("checkpoint").With("source", o(`{"kind":"plugin","plugin":"compact","compactionId":"c"}`))).With(
				"surfaceOp", o(`{"op":"replace","startSeq":1,"endSeq":4}`), "sourceEventSeqs", j(`[1,4,5,6]`)),
			row("compaction/end", `{"compactionId":"c","turn":2}`),
			row("command/run", `{"commandId":"cmd","name":"test","source":{"kind":"user"}}`),
			row("command/done", `{"commandId":"cmd","kind":"success","sourceEventSeq":7}`),
			row("session/title", `{"title":"title","source":{"kind":"generated"},"messageSeqs":[1,4]}`),
			sf.NewObject("type", "session/title-llm-request", "data", sf.NewObject("messageSeqs", j(`[1,4]`), "messages", sf.Arr(titleMessage))),
			row("session-log-deepseek/delivery-accepted", `{"sessionId":"restart","sessionFormatVersion":3,"throughSeq":12}`),
			userRow(restartUser("capture").With("source", o(`{"kind":"plugin","plugin":"session-reference","sessionId":"other","seq":4,"sessionFormatVersion":3}`))),
			row("external/opaque", `{"seq":4}`).With("ignorable", true, "sourceEventSeqs", j(`[4]`), "surfaceOp", o(`{"opaque":4}`)),
			end(2),
		))
		original := rt(eventsValue(source))
		artifact := must(restartRestore(source, nil))
		expectMatch(t, artifact.Events[7], j(`{"data":{"shadowedRange":{"start":1,"end":5},"shadowedSeqs":[1,5]}}`))
		expectMatch(t, artifact.Events[8], j(`{"sourceEventSeqs":[1,5,6,7],"surfaceOp":{"op":"replace","startSeq":1,"endSeq":5}}`))
		expectMatch(t, artifact.Events[11], j(`{"data":{"sourceEventSeq":8}}`))
		expectMatch(t, artifact.Events[12], j(`{"data":{"messageSeqs":[1,5]}}`))
		expectMatch(t, artifact.Events[13], sf.NewObject("data", sf.NewObject("messageSeqs", j(`[1,5]`), "messages", sf.Arr(titleMessage))))
		expectEqual(t, artifact.Events[14].At("data"), source[13].At("data"))
		expectMatch(t, artifact.Events[15], j(`{"data":{"source":{"kind":"session-reference","sessionId":"other","seq":4,"sessionFormatVersion":3}}}`))
		expectEqual(t, artifact.Events[16], source[15].With("type", "plugin:external/opaque", "seq", 16))
		expectEqual(t, artifact.Header, restartNative)
		ids := derivedMessageIDs(t, adoptDetached(t, artifact))
		if len(ids) != 2 || ids[0] != "checkpoint" || ids[1] != "capture" {
			t.Fatalf("derived ids %v", ids)
		}
		expectEqual(t, eventsValue(source), original)
	})

	t.Run("remaps image offload targets while retaining occurrence indexes and image identities", func(t *testing.T) {
		image := o(`{"type":"image","attachment":{"attachmentId":"image","mediaType":"image/png","bytes":1,"width":1,"height":1}}`)
		artifact := must(restartRestore(restartEvents(rows(prefix(), start(2),
			sf.NewObject("type", "user/message", "data", restartUser("picture").With("content", sf.Arr(image)), "surfaceOp", "append"),
			row("image/offload", `{"targets":[{"seq":5,"imageIndexes":[0]}]}`), end(2),
		)), nil))
		expectMatch(t, artifact.Events[7], j(`{"data":{"targets":[{"seq":6,"imageIndexes":[0]}]}}`))
		expectEqual(t, artifact.Header, restartNative)
		expectMatch(t, derivedMessagesValue(t, adoptDetached(t, artifact, imageoffload.ImageOffloadProjection)), j(`[
			{"id":"picture","content":[{"type":"image","attachment":{"attachmentId":"image","mediaType":"image/png","bytes":1,"width":1,"height":1},"offloaded":true}]}]`))
	})

	t.Run("remaps the final inherited cut and validates delivery ownership in source coordinates", func(t *testing.T) {
		seeded := restartHeader.With("isSeeded", true, "parentSession", "parent")
		marker := row("session/end-seed", `{"inherited":true}`)
		foreign := row("session-log-deepseek/delivery-accepted", `{"sessionId":"parent","throughSeq":4,"sessionFormatVersion":3}`)
		source := restartEvents(rows(prefix(), start(2), foreign, end(2), marker))
		if got := must(restartRestore(source, seeded)).InheritedEventCount; got != 8 {
			t.Fatalf("cut %d", got)
		}
		if got := must(restartRestore(restartEvents(rows(prefix(), start(2), marker, foreign, marker)), seeded)).InheritedEventCount; got != 8 {
			t.Fatalf("cut %d", got)
		}
		if got := must(restartRestore(restartEvents(rows(prefix(), end(1), marker, start(2), splice(), start(3))), seeded)).InheritedEventCount; got != 5 {
			t.Fatalf("cut %d", got)
		}
		_, err := restartRestore(restartEvents(rows(prefix(), start(2), marker, foreign)), seeded)
		expectErrorText(t, err, "wrong Session")
		current := must(v4.CreateSessionFormatV3ToV4([]sf.Value{}).CreateStage(sf.MigrationStageInput{
			SourceHeader: seeded, TargetHeader: seeded.With("version", 4), SourceKind: "decoded", SourceInheritedEventCount: sf.Count(7),
		}))
		output := &sf.EventCollector{}
		expectNoError(t, current.TransformRun(testRun{source}, output))
		if must(current.Finish(output)) != 8 {
			t.Fatal("expected cut 8")
		}
		expectEqual(t, eventsValue(output.Values), eventsValue(must(restartRestore(source, seeded)).Events))
	})

	t.Run("refuses unresolved tool advertisements even when a restart has the expected splice", func(t *testing.T) {
		assistant := o(`{"type":"assistant/message","data":{"turn":1,"step":1,"stream":[],"message":{
			"id":"assistant","role":"assistant","source":{"kind":"model","provider":"mock","model":"mock"},
			"content":[{"type":"tool-call","id":"call","name":"test","arguments":"{}"}]}},"surfaceOp":"append"}`)
		_, err := restartRestore(restartEvents(rows(prefix()[:2], assistant, prefix()[2:], start(2))), nil)
		expectErrorText(t, err, "unresolved")
	})

	t.Run("remaps prune ranges and optional command references without interpreting unrelated data", func(t *testing.T) {
		expectJSON(t, must(v4.RemapV3References(row("compaction/prune", `{"shadowedRange":{"start":0,"end":1},"shadowedSeqs":[0,1]}`).With("seq", 2, "time", 1), 3, []int{0, 2})).At("data"),
			`{"shadowedRange":{"start":0,"end":2},"shadowedSeqs":[0,2]}`)
		expectJSON(t, must(v4.RemapV3References(row("command/done", `{"commandId":"c","kind":"error"}`).With("seq", 1, "time", 1), 2, []int{0})).At("data"),
			`{"commandId":"c","kind":"error"}`)
		if must(v4.RemapV3References(o(`{"type":"feedback/record","data":null,"seq":1,"time":1}`), 2, []int{0})).At("data") != nil {
			t.Fatal("expected null data")
		}
	})

	for _, source := range []*sf.Object{
		o(`{"type":"command/done","data":null}`),
		row("command/done", `{"sourceEventSeq":2}`),
		row("command/done", `{"sourceEventSeq":-1}`),
		row("session/title", `{"messageSeqs":null}`),
		row("image/offload", `{"targets":null}`),
		row("image/offload", `{"targets":[null]}`),
	} {
		t.Run("refuses malformed source references after insertion: "+sf.Stringify(source), func(t *testing.T) {
			_, err := v4.RemapV3References(source.With("seq", 2, "time", 1), 3, []int{0, 2})
			expectAnyError(t, err)
		})
	}
}
