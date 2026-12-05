// Port of DSH packages/session/session-format-v3-to-v4/tests/fork.spec.ts.
//
// forkArtifact is a Go-only fixture reconstructing the seed that
// Session.create + buildForkSeed produce (DSH packages/core/session/src/
// fork.ts, repair.ts); event times are fixed instead of Date.now(), and the
// assistant message id is fixed instead of createMessage's generated id.
//
// Both the nested grandchild fork and the pruned-fork round trip run against
// the ported dsh-session, TokenMeter and ToolResultPruner.

package sessionformatv3tov4_test

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	pruner "github.com/zeokeel/zeokeel/packages/compaction/compaction-tool-result-pruner"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/token-meter"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
	"github.com/zeokeel/zeokeel/packages/session/session-projection"
)

const forkedNotStarted = "The history inherited by this branch has no record of this tool call starting. The parent session may have executed it after the fork point. Decide whether to retry from the tool semantics: retry only if the operation is read-only or idempotent; if it may have side effects, first verify external state or ask the user. Do not retry blindly."

func forkArtifact() *sf.Artifact {
	return &sf.Artifact{
		Header:              o(`{"version":4,"id":"fork-child","createdAt":1,"delegationDepth":0,"isSeeded":true,"parentSession":"fork-parent"}`),
		InheritedEventCount: 3,
		Events: events(
			j(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
			j(`{"type":"step/start","seq":1,"time":2,"data":{"turn":1,"step":1}}`),
			j(`{"type":"assistant/message","seq":2,"time":3,"data":{"turn":1,"step":1,"stream":[],"message":{"id":"assistant-message","role":"assistant",
				"source":{"kind":"model","provider":"mock","model":"mock"},"content":[{"type":"tool-call","id":"read-one","name":"read","arguments":"{}"}]}},"surfaceOp":"append"}`),
			j(`{"type":"session/end-seed","seq":3,"time":3,"data":{"inherited":true}}`),
			sf.NewObject("type", "tool/result", "seq", 4, "time", 3, "data", sf.NewObject("turn", 1, "step", 1,
				"message", sf.NewObject("id", "forked-tool-result-read-one-4", "role", "tool", "toolCallId", "read-one", "isError", true,
					"source", o(`{"kind":"tool","callId":"read-one"}`), "content", sf.Arr(sf.NewObject("type", "text", "text", forkedNotStarted))),
				"error", o(`{"name":"ToolNotStartedError","code":"TOOL_NOT_STARTED"}`)), "surfaceOp", "append"),
			j(`{"type":"step/end","seq":5,"time":3,"data":{"turn":1,"step":1}}`),
			j(`{"type":"turn/end","seq":6,"time":3,"data":{"turn":1,"reason":{"kind":"forked"}}}`),
		),
	}
}

func forkRestore(evs []sf.Event) (*sf.Artifact, error) {
	base := forkArtifact()
	return v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: base.Header, InheritedEventCount: base.InheritedEventCount, Events: evs}, knownOf(evs))
}

func forkResultIndex(evs []sf.Event) int {
	for i, e := range evs {
		if sf.EventType(e) == "tool/result" {
			return i
		}
	}
	return -1
}

func TestV4ForkResults(t *testing.T) {
	codec := v4.ReleasedV4SessionFormatCodec

	t.Run("ignores non-object fork-result data and validates non-object sources", func(t *testing.T) {
		expectNoError(t, v4.AssertV4ForkResult(j(`{"type":"tool/result","data":null}`)))
		expectErrorText(t, v4.AssertV4ForkResult(j(`{"type":"tool/result","seq":0,"surfaceOp":"append","data":{
			"error":{"code":"TOOL_NOT_STARTED","name":"ToolNotStartedError"},
			"message":{"id":"forked-tool-result-undefined-0","role":"tool","toolCallId":"call-1","isError":true,
				"source":null,"content":[{"type":"text","text":"not started"}]}}}`)), "invalid V4 not-started fork result")
	})

	t.Run("persists original fork IDs and wording, restores relationships and retains nested inherited cuts", func(t *testing.T) {
		child := forkArtifact()
		original := child.Events
		before := sf.Stringify(eventsValue(original))
		physical := must(codec.EncodeHeader(child.Header, child.InheritedEventCount))
		decoder := must(codec.CreateDecoder(physical, sf.RecoveryStrict))
		output := &sf.EventCollector{}
		for _, event := range original {
			row := must(codec.EncodeEvent(event))
			expectNoError(t, v4.AssertV4RowAdmission(row, nil))
			expectNoError(t, decoder.DecodeRow(row, output))
		}
		if must(decoder.Finish(output)) != 3 {
			t.Fatal("expected cut 3")
		}
		expectEqual(t, eventsValue(output.Values), eventsValue(original))
		restored := must(forkRestore(output.Values))
		if len(restored.Events) != len(output.Values) || &restored.Events[0] != &output.Values[0] {
			t.Fatal("expected the same events")
		}
		if sf.Stringify(eventsValue(original)) != before {
			t.Fatal("events mutated")
		}
		result := original[forkResultIndex(original)]
		id := result.At("data").(*sf.Object).At("message").(*sf.Object).At("id")
		if id != "forked-tool-result-read-one-"+sf.FormatNumber(float64(sf.EventSeq(result))) {
			t.Fatalf("id %v", id)
		}
		if !strings.Contains(sf.Stringify(result), "The parent session may have executed it after the fork point.") {
			t.Fatal("missing fork wording")
		}
		// The nested grandchild fork: buildForkSeed over the child's events up to
		// the forked tool result, entered as a detached Session and restored.
		seed := session.BuildForkSeed(sessionEvents(t, original), session.SessionSeq(sf.EventSeq(result)))
		grandchild := &sf.Artifact{
			Header:              o(`{"version":4,"id":"fork-grandchild","createdAt":1,"delegationDepth":0,"isSeeded":true,"parentSession":"fork-child"}`),
			InheritedEventCount: int(sf.EventSeq(result)) + 1,
			Events:              seedValues(seed),
		}
		if _, err := v4.RestoreReleasedV4Artifact(grandchild, knownOf(original)); err != nil {
			t.Fatalf("grandchild fork: %v", err)
		}
	})

	t.Run("rejects incomplete persisted result fields through V4 restoration", func(t *testing.T) {
		original := forkArtifact().Events
		index := forkResultIndex(original)
		data := original[index].At("data").(*sf.Object)
		message := data.At("message").(*sf.Object)
		for _, invalid := range []sf.Value{nil, data.With("message", message.With("source", nil))} {
			evs := append([]sf.Event{}, original...)
			evs[index] = original[index].With("data", invalid)
			_, err := forkRestore(evs)
			expectAnyError(t, err)
		}
	})

	for _, c := range []struct {
		name   string
		mutate func(row *sf.Object)
	}{
		{"ID sequence", func(row *sf.Object) { forkMessage(row).Set("id", "forked-tool-result-read-one-0") }},
		{"error name", func(row *sf.Object) { row.At("data").(*sf.Object).At("error").(*sf.Object).Set("name", "OtherError") }},
		{"call ID", func(row *sf.Object) { forkMessage(row).Set("toolCallId", "different") }},
		{"error result", func(row *sf.Object) { forkMessage(row).Set("isError", false) }},
		{"source references", func(row *sf.Object) { row.Set("sourceEventSeqs", j(`[2]`)) }},
		{"content", func(row *sf.Object) { forkMessage(row).Set("content", sf.Arr()) }},
	} {
		t.Run("rejects malformed fork "+c.name, func(t *testing.T) {
			evs := forkArtifact().Events // freshly built: safe to mutate (structuredClone)
			result := evs[forkResultIndex(evs)]
			c.mutate(result)
			_, err := forkRestore(evs)
			expectAnyError(t, err)
			expectAnyError(t, v4.AssertV4RowAdmission(result, nil))
		})
	}
}

func forkMessage(row *sf.Object) *sf.Object {
	return row.At("data").(*sf.Object).At("message").(*sf.Object)
}

// DSH fork.spec.ts: "round trips a pruned fork result while preserving its
// original message identity". Needs the live TokenMeter + ToolResultPruner
// composition (both ported).
func TestPrunedForkResultRoundTrip(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []cordis.Plugin{session.Plugin{}, sessionprojection.Plugin{}, tokenmeter.Plugin{}} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	resolved, err := pruner.ResolveConfig(pruner.ToolResultPruneConfig{
		ThresholdChars: ptr(300), HeadChars: ptr(100), TailChars: ptr(100),
	})
	if err != nil {
		t.Fatal(err)
	}
	service := pruner.NewToolResultPruner(root, resolved)

	base := forkArtifact()
	header := must(session.ValidateRestoredSessionHeader("fork-child", base.Header))
	cut := session.SessionLogOffset(base.InheritedEventCount)
	child, err := session.NewSession("fork-child", sessionEvents(t, base.Events), &header, &cut, nil)
	if err != nil {
		t.Fatal(err)
	}
	original, ok := child.EventAt(session.SessionSeq(forkResultIndex(base.Events)))
	if !ok {
		t.Fatal("missing forked result")
	}
	if _, err := child.Append(session.EventTurnStart, session.TurnStartData{Turn: 2}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := child.Append(session.EventStepStart, session.StepData{Turn: 2, Step: 1}, nil); err != nil {
		t.Fatal(err)
	}
	pruned, err := service.PruneSession(child)
	if err != nil {
		t.Fatal(err)
	}
	if len(pruned.Pruned) != 1 {
		t.Fatalf("pruned %d", len(pruned.Pruned))
	}
	if _, err := child.Append(session.EventStepEnd, session.StepData{Turn: 2, Step: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := child.Append(session.EventTurnEnd, map[string]any{"turn": 2, "reason": map[string]any{"kind": "completed"}}, nil); err != nil {
		t.Fatal(err)
	}
	snapshot := child.SnapshotEvents(0, child.Seq())
	replacement := snapshot[pruned.Pruned[0].ReplacementSeq]
	replacementData, _ := sf.AsObject(replacement.Data)
	message, _ := sf.AsObject(replacementData.At("message"))
	originalData, _ := sf.AsObject(original.Data)
	originalMessage, _ := sf.AsObject(originalData.At("message"))
	if message.At("id") != originalMessage.At("id") {
		t.Fatalf("message identity %v", message.At("id"))
	}
	if sf.Stringify(seqValuesForTest(replacement.SourceEventSeqs)) != sf.Stringify(seqValuesForTest([]session.SessionSeq{original.Seq})) {
		t.Fatalf("sourceEventSeqs %v", replacement.SourceEventSeqs)
	}
	if !strings.Contains(sf.Stringify(replacement.ToObject()), "pruned") {
		t.Fatalf("missing prune marker: %s", sf.Stringify(replacement.ToObject()))
	}
	// The artifact round trips through the physical codec and the released
	// restore, then rejects a self-citing or re-keyed replacement.
	artifact := &sf.Artifact{Header: base.Header, InheritedEventCount: base.InheritedEventCount, Events: seedValues(snapshot)}
	reopened, err := canonicalReopen(artifact)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	expectEqual(t, artifactValue(reopened), artifactValue(artifact))

	replacementEvent := replacement.ToObject()
	for _, mutate := range []func() sf.Event{
		func() sf.Event {
			return replacementEvent.With("sourceEventSeqs", j(`[`+sf.FormatNumber(float64(replacement.Seq))+`]`))
		},
		func() sf.Event {
			return replacementEvent.With("data", replacementData.With("message", message.With("id", "forked-tool-result-read-one-"+sf.FormatNumber(float64(replacement.Seq)))))
		},
	} {
		changed := append([]sf.Event{}, seedValues(snapshot)...)
		changed[pruned.Pruned[0].ReplacementSeq] = mutate()
		if _, err := v4.RestoreReleasedV4Artifact(&sf.Artifact{Header: base.Header, InheritedEventCount: base.InheritedEventCount, Events: changed}, knownOf(changed)); err == nil {
			t.Fatal("expected a refusal")
		}
	}
}

func seqValuesForTest(seqs []session.SessionSeq) []float64 {
	out := make([]float64, len(seqs))
	for i, seq := range seqs {
		out[i] = float64(seq)
	}
	return out
}

func ptr[T any](value T) *T { return &value }
