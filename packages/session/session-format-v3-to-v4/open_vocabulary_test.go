// Port of DSH packages/session/session-format-v3-to-v4/tests/open-vocabulary.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

// openArtifact assigns dense seq/time to every row (`{ ...event, seq, time: seq }`).
func openArtifact(rows ...string) *sf.Artifact {
	evs := make([]sf.Event, len(rows))
	for i, row := range rows {
		evs[i] = o(row).With("seq", i, "time", i)
	}
	return &sf.Artifact{
		Header:              o(`{"version":4,"id":"open-vocabulary","createdAt":1,"delegationDepth":0,"isSeeded":false}`),
		InheritedEventCount: 0,
		Events:              evs,
	}
}

func TestKnownV4EventInterpretation(t *testing.T) {
	t.Run("keeps unknown ignorable payloads and coordinates opaque to every native semantic pass", func(t *testing.T) {
		var rows []string
		for _, typ := range []string{"tool/result", "system/message", "request/header", "session/title-llm-request", "subagent/catalog", "session-log-deepseek/delivery-accepted", "compaction/start", "compaction/end", "session/end-seed"} {
			rows = append(rows, `{"type":"`+typ+`","data":null,"ignorable":true}`)
		}
		unknownCount := len(rows)
		rows = append(rows, `{"type":"turn/start","data":{"turn":1}}`, `{"type":"turn/end","data":{"turn":1}}`)
		input := openArtifact(rows...)
		before := sf.Stringify(eventsValue(input.Events))
		if got := must(v4.RestoreReleasedV4Artifact(input, set("turn/start", "turn/end"))); got != input {
			t.Fatal("expected the same artifact")
		}
		if sf.Stringify(eventsValue(input.Events)) != before {
			t.Fatal("artifact was mutated")
		}
		if sf.EventSeq(input.Events[len(input.Events)-1]) != unknownCount+1 {
			t.Fatal("unexpected final seq")
		}
	})

	t.Run("does not let an opaque end-seed clear an owned compaction", func(t *testing.T) {
		input := openArtifact(
			`{"type":"compaction/start","data":{"compactionId":"owner","turn":null}}`,
			`{"type":"session/end-seed","data":{},"ignorable":true}`,
			`{"type":"turn/start","data":{"turn":1}}`,
		)
		_, err := v4.RestoreReleasedV4Artifact(input, set("compaction/start", "turn/start"))
		expectError(t, err, `crosses an open compaction`)
	})

	t.Run("does not reinterpret an unknown ignorable user row through a known title citation", func(t *testing.T) {
		input := openArtifact(
			`{"type":"user/message","data":null,"ignorable":true}`,
			`{"type":"session/title","data":{"title":"title","source":{"kind":"generated"},"messageSeqs":[0]}}`,
		)
		_, err := v4.RestoreReleasedV4Artifact(input, set("session/title"))
		expectError(t, err, `earlier human user/message`)
	})

	t.Run("still validates known events marked ignorable", func(t *testing.T) {
		input := openArtifact(`{"type":"tool/result","data":null,"ignorable":true}`)
		_, err := v4.RestoreReleasedV4Artifact(input, set("tool/result"))
		expectError(t, err, `data must be an object`)
	})

	t.Run("still validates unknown envelopes and refuses unknown required types", func(t *testing.T) {
		_, err := v4.RestoreReleasedV4Artifact(openArtifact(`{"type":"external/event","data":null}`), set())
		expectError(t, err, `unknown event type`)
		input := openArtifact(`{"type":"external/event","data":null,"ignorable":true}`)
		input.Events[0] = input.Events[0].With("seq", 3)
		_, err = v4.RestoreReleasedV4Artifact(input, set())
		expectError(t, err, `not dense`)
	})
}
