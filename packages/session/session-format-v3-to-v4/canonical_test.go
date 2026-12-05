// Port of DSH packages/session/session-format-v3-to-v4/tests/canonical.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

var canonicalHeader = o(`{"type":"session","version":2,"id":"canonical-v4","createdAt":1,"isSeeded":true,"parentSession":"parent","delegationDepth":0}`)

func canonicalSource() []sf.Event {
	user := o(`{"id":"context","role":"user","source":{"kind":"plugin","plugin":"@deepseek-ai/dsh-system-prompt"},"content":[{"type":"text","text":"context"}]}`)
	dispatch := o(`{"rootCallId":"root","parentCallId":"root","subCallId":"child","name":"test","arguments":{"kind":"plugin","plugin":"tools-ptc"}}`)
	input := []*sf.Object{
		row("turn/start", `{"turn":1}`),
		row("step/start", `{"turn":1,"step":1}`),
		row("request/header", `{"reason":"initial","header":{"config":{"provider":"mock","model":"mock"},"system":"system","tools":[]}}`),
		sf.NewObject("type", "user/message", "surfaceOp", "append", "data", user),
		sf.NewObject("type", "tool/code-dispatch-start", "data", dispatch),
		sf.NewObject("type", "tool/code-dispatch", "data", dispatch.With("isError", false, "content", sf.Arr())),
		sf.NewObject("type", "user/message", "surfaceOp", o(`{"op":"replace","start":3,"end":3}`), "sourceEventSeqs", j(`[3]`),
			"data", user.With("id", "replacement", "source", o(`{"kind":"plugin","plugin":"tools-code-mode"}`))),
		row("request/header", `{"reason":"change","header":{"config":{"provider":"mock","model":"mock"},"system":""}}`),
		row("step/end", `{"turn":1,"step":1}`),
		row("turn/end", `{"turn":1,"reason":{"kind":"completed"}}`),
		row("session/end-seed", `{"inherited":true}`),
	}
	out := make([]sf.Event, len(input))
	for seq, event := range input {
		out[seq] = event.With("seq", seq, "time", seq+1)
	}
	return out
}

func canonicalMigrated() (*sf.Artifact, error) {
	return restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), canonicalHeader, strictCurrent, eventsValue(canonicalSource())...)
}

func canonicalReopen(artifact *sf.Artifact) (*sf.Artifact, error) {
	header, err := sessionFormatCatalog.EncodeCurrentHeader(artifact.Header, artifact.InheritedEventCount)
	if err != nil {
		return nil, err
	}
	restore, err := sessionFormatCatalog.CreateRestore(header, strictCurrent)
	if err != nil {
		return nil, err
	}
	for _, event := range artifact.Events {
		encoded, err := sessionFormatCatalog.EncodeCurrentEvent(event)
		if err != nil {
			return nil, err
		}
		if err := restore.DecodeRow(encoded); err != nil {
			return nil, err
		}
	}
	return restore.Finish()
}

func eventsOfType(evs []sf.Event, typ string) []sf.Event {
	var out []sf.Event
	for _, e := range evs {
		if sf.EventType(e) == typ {
			out = append(out, e)
		}
	}
	return out
}

func TestCanonicalV4Integration(t *testing.T) {
	t.Run("composes seeded systems, source ownership, PTC, canonical replacements and native round-trip", func(t *testing.T) {
		target := must(canonicalMigrated())
		if sf.HeaderVersion(target.Header) != 4 || target.InheritedEventCount != 13 {
			t.Fatalf("got v%d cut %d", sf.HeaderVersion(target.Header), target.InheritedEventCount)
		}
		systems := eventsOfType(target.Events, "system/message")
		if len(systems) != 3 {
			t.Fatalf("got %d systems", len(systems))
		}
		for _, system := range systems {
			expectMatch(t, system.At("data"), j(`{"message":{"role":"system","source":{"kind":"system-prompt"}}}`))
		}
		users := eventsOfType(target.Events, "user/message")
		expectMatch(t, users[0].At("data"), j(`{"source":{"kind":"runtime-context"}}`))
		expectMatch(t, users[1], j(`{"surfaceOp":{"op":"replace","startSeq":5,"endSeq":5},"sourceEventSeqs":[5],"data":{"source":{"kind":"ptc-mode"}}}`))
		expectMatch(t, eventsOfType(target.Events, "tool/ptc-dispatch")[0].At("data"), j(`{"arguments":{"kind":"plugin","plugin":"tools-ptc"}}`))
		before := sf.Stringify(artifactValue(target))
		if must(v4.RestoreReleasedV4Artifact(target, knownOf(target.Events))) != target {
			t.Fatal("expected the same artifact")
		}
		expectEqual(t, artifactValue(must(canonicalReopen(target))), artifactValue(target))
		if sf.Stringify(artifactValue(target)) != before {
			t.Fatal("artifact mutated")
		}
	})

	for _, override := range []string{`{"sourceEventSeqs":[]}`, `{"surfaceOp":{"op":"replace","start":0,"end":0}}`} {
		t.Run("rejects noncanonical native metadata "+override, func(t *testing.T) {
			target := must(canonicalMigrated())
			evs := append([]sf.Event{}, target.Events...)
			for i, e := range evs {
				if sf.EventType(e) == "system/message" {
					bad := e.Clone()
					o(override).Range(func(k string, v sf.Value) bool { bad.Set(k, v); return true })
					evs[i] = bad
					break
				}
			}
			_, err := canonicalReopen(&sf.Artifact{Header: target.Header, InheritedEventCount: target.InheritedEventCount, Events: evs})
			expectAnyError(t, err)
		})
	}

	t.Run("leaves common event and message validation to current Session restoration", func(t *testing.T) {
		decoder, output := recoverableAfterNull(t, canonicalHeader.With("version", 4, "isSeeded", false))
		if must(decoder.Finish(output)) != 0 {
			t.Fatal("expected cut 0")
		}
	})

	t.Run("keeps earlier-generation delivery markers ignored and validates native current ownership", func(t *testing.T) {
		marker := func(version int) sf.Event {
			return sf.NewObject("type", "session-log-deepseek/delivery-accepted", "seq", 0, "time", 1,
				"data", sf.NewObject("sessionId", "other", "throughSeq", 0, "sessionFormatVersion", version))
		}
		artifact := &sf.Artifact{Header: canonicalHeader.Without("type").With("version", 4, "isSeeded", false), Events: []sf.Event{marker(3)}}
		if must(v4.RestoreReleasedV4Artifact(artifact, set(sf.EventType(marker(3))))) != artifact {
			t.Fatal("expected the same artifact")
		}
		_, err := v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: artifact.Header, Events: []sf.Event{
			o(`{"type":"feedback/record","seq":0,"time":1,"ignorable":true,"data":{}}`), marker(4).With("seq", 1),
		}}, set("feedback/record", sf.EventType(marker(4))))
		expectError(t, err, `wrong Session`)
		_, err = restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), canonicalHeader.With("version", 3, "isSeeded", false), strictCurrent,
			j(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`), marker(3).With("seq", 1, "time", 2))
		expectError(t, err, `wrong Session`)
	})

	t.Run("retains native compaction checkpoint sources during restoration", func(t *testing.T) {
		artifact := &sf.Artifact{
			Header: o(`{"version":4,"id":"compact-v4","createdAt":1,"isSeeded":false,"delegationDepth":0}`),
			Events: events(
				j(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
				j(`{"type":"user/message","seq":1,"time":2,"data":{"id":"input","role":"user","source":{"kind":"user"},"content":[{"type":"text","text":"input"}]},"surfaceOp":"append"}`),
				j(`{"type":"compaction/start","seq":2,"time":3,"data":{"compactionId":"compact-1","turn":1}}`),
				j(`{"type":"compaction/summary","seq":3,"time":4,"data":{"compactionId":"compact-1","summary":[{"type":"text","text":"summary"}],
					"shadowedRange":{"start":1,"end":1},"shadowedSeqs":[1],"shadowedTokenCount":1,"provider":"mock","model":"mock"}}`),
				j(`{"type":"user/message","seq":4,"time":5,"data":{"id":"checkpoint","role":"user","source":{"kind":"compact-checkpoint","compactionId":"compact-1"},
					"content":[{"type":"text","text":"summary"}]},"surfaceOp":{"op":"replace","startSeq":1,"endSeq":1},"sourceEventSeqs":[2,3,1]}`),
				j(`{"type":"compaction/end","seq":5,"time":6,"data":{"compactionId":"compact-1","turn":1}}`),
				j(`{"type":"turn/end","seq":6,"time":7,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
			),
		}
		if must(v4.RestoreReleasedV4Artifact(artifact, knownOf(artifact.Events))) != artifact {
			t.Fatal("expected the same artifact")
		}
		expectMatch(t, artifact.Events[4].At("data"), j(`{"source":{"kind":"compact-checkpoint","compactionId":"compact-1"}}`))
	})
}
