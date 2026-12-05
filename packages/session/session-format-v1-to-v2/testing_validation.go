// Port of DSH packages/session/session-format-v1-to-v2/src/testing/validation.ts.
//
// Test-only validator of the frozen released-v2 writer image (exported so
// sibling packages' tests can use it, as DSH's src/testing modules are).

package sessionformatv1tov2

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
)

var releasedV2EventTypeSet = set(ReleasedV2EventTypes...)

// AssertReleasedV2Artifact validates the frozen released-v2 writer image in tests.
func AssertReleasedV2Artifact(artifact *sf.Artifact) (err error) {
	defer catch(&err)
	check(AssertReleasedV2PhysicalArtifact(artifact))
	for index, event := range artifact.Events {
		typ := eventTypeOf(event)
		disposition, ok := ReleasedV2EventDispositions[typ]
		if !ok {
			throw(sf.Unsupportedf("format v2 contains unknown event type %s at seq %d", sf.Stringify(event.At("type")), index))
		}
		if surfaceTypes[typ] {
			check(v0.AssertReleasedSurfaceMetadata(event, index, typ, "forbid-assistant"))
		}
		assertPayload(event, disposition)
	}
	must(RestoreReleasedV2Artifact(artifact, releasedV2EventTypeSet))
	return nil
}

func assertPayload(event sf.Event, disposition v0.ReleasedV0PayloadDisposition) {
	typ := eventTypeOf(event)
	label := typ + " " + jsString(event.At("seq"))
	data := must(ReleasedV2Record(event.At("data"), label+" data"))
	check(AssertReleasedV2Keys(data, disposition.Required, disposition.Optional, label+" data"))
	for _, key := range disposition.Opaque {
		if data.Has(key) {
			must(sf.SnapshotSessionFormatJson(data.At(key), label+" opaque "+key))
		}
	}
	if typ == "assistant/attempt" || typ == "assistant/message" {
		turn := must(sf.SessionFormatCount(data.At("turn"), label+" turn"))
		step := must(sf.SessionFormatCount(data.At("step"), label+" step"))
		assembler := newBlockAssembler()
		timed, err := func() ([]timedStreamChunk, error) {
			timed, err := expandAssistantStream(data.At("stream"))
			if err != nil {
				return nil, err
			}
			for _, member := range timed {
				if err := v0.AssertReleasedPayloadSemantics(sf.NewObject(
					"type", "assistant/chunk",
					"seq", event.At("seq"),
					"time", member.time,
					"data", sf.NewObject("turn", turn, "step", step, "chunk", member.chunk),
				), 2); err != nil {
					return nil, err
				}
				if err := assembler.push(member.chunk); err != nil {
					return nil, err
				}
			}
			return timed, nil
		}()
		if err != nil {
			throw(&sf.Error{Message: label + " has an invalid embedded stream", Cause: err})
		}
		if typ == "assistant/attempt" {
			return
		}
		check(v0.AssertReleasedPayloadSemantics(event, 2))
		if len(timed) > 0 {
			message := must(ReleasedV2Record(data.At("message"), "assistant/message "+jsString(event.At("seq"))+" message"))
			var content []sf.Value
			if data.At("interrupted") == true {
				content = must(assembler.interruptedBlocks())
			} else {
				content = must(assembler.blocks())
			}
			if !sf.DeepEqual(message.At("content"), content) {
				throw(sf.Errorf("assistant/message %s message content disagrees with its embedded stream", jsString(event.At("seq"))))
			}
			if !sf.DeepEqual(data.At("usage"), assembler.usage) {
				throw(sf.Errorf("assistant/message %s usage disagrees with its embedded stream", jsString(event.At("seq"))))
			}
			source := must(ReleasedV2Record(message.At("source"), "assistant/message "+jsString(event.At("seq"))+" source"))
			if !sf.DeepEqual(source.At("replayState"), must(assembler.replay())) {
				throw(sf.Errorf("assistant/message %s replay state disagrees with its embedded stream", jsString(event.At("seq"))))
			}
		}
		return
	}
	if typ == "session/end-seed" {
		if v := data.At("inherited"); !sf.IsUndefined(v) && v != true {
			throw(sf.Errorf("session/end-seed %s inherited must be true when present", jsString(event.At("seq"))))
		}
		return
	}
	check(v0.AssertReleasedPayloadSemantics(event, 2))
}
