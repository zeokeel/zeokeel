// Port of DSH packages/session/session-format-v2-to-v3/src/validation.ts.
//
// Native V3 system-head validation with a private view for frozen non-system relationships.

package sessionformatv2tov3

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v1 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
)

// AssertReleasedV3Header validates v3 logical metadata with the released-v2 fields.
func AssertReleasedV3Header(header sf.Header) error {
	if !sf.StrictEqual(header.At("version"), 3) {
		return sf.Errorf("expected format v3 header")
	}
	return v1.AssertReleasedV2Header(header.With("version", 2))
}

type openStep struct{ turn, step sf.Value }

// RestoreReleasedV3Artifact validates system ownership, protected-head
// operations, ordinary relationships, and inherited cut. The private
// relationship view never escapes; the returned artifact is unchanged.
func RestoreReleasedV3Artifact(artifact *sf.Artifact, knownEventTypes map[string]bool) (out *sf.Artifact, err error) {
	defer catch(&err)
	check(AssertReleasedV3Header(artifact.Header))
	var step *openStep
	head := -1.0
	hasHead := false
	hasSurface := false
	events := make([]sf.Event, len(artifact.Events))
	for i, event := range artifact.Events {
		check(AssertV3EventAdmission(event))
		assertV3Event(event, knownEventTypes)
		typ := eventType(event)
		system := typ == "system/message"
		if typ == "step/start" {
			data := record(event.At("data"), typ)
			step = &openStep{turn: data.At("turn"), step: data.At("step")}
		} else if typ == "step/end" || typ == "turn/end" {
			step = nil
		}
		headIs := func(v sf.Value) bool { return hasHead && sf.StrictEqual(v, head) }
		if system {
			data := record(event.At("data"), "system/message")
			if step == nil || !sf.StrictEqual(step.turn, data.At("turn")) || !sf.StrictEqual(step.step, data.At("step")) {
				throw(sf.Errorf("system/message does not match an open step"))
			}
			operation := event.At("surfaceOp")
			if hasSurface && !hasHead {
				throw(sf.Errorf("system/message requires a protected first surface head"))
			}
			if operation == "append" {
				if !hasSurface {
					head, hasHead = num(event.At("seq")), true
				}
			} else {
				replace := record(operation, "system replacement")
				if headIs(replace.At("startSeq")) || headIs(replace.At("endSeq")) {
					if !headIs(replace.At("startSeq")) || !headIs(replace.At("endSeq")) {
						throw(sf.Errorf("system/message must replace exactly the current system head"))
					}
					head = num(event.At("seq"))
				}
			}
		} else if surfaceTypes[typ] && event.At("surfaceOp") != "append" {
			replace := record(event.At("surfaceOp"), "surface replacement")
			if headIs(replace.At("startSeq")) || headIs(replace.At("endSeq")) {
				throw(sf.Errorf("surface replacement cannot shadow the protected system head"))
			}
		}
		if typ == "compaction/prune" || typ == "compaction/summary" {
			data := record(event.At("data"), typ)
			if seqs, ok := sf.AsArray(data.At("shadowedSeqs")); ok {
				for _, seq := range seqs {
					if headIs(seq) {
						throw(sf.Errorf("compaction cannot shadow the protected system head"))
					}
				}
			}
		}
		if surfaceTypes[typ] {
			hasSurface = true
		}
		projected := relationshipEvent(event)
		if !surfaceTypes[typ] || event.At("surfaceOp") == "append" {
			events[i] = projected
			continue
		}
		replacement := record(event.At("surfaceOp"), "surface replacement")
		events[i] = projected.With("surfaceOp", sf.NewObject("op", "replace", "start", replacement.At("startSeq"), "end", replacement.At("endSeq")))
	}
	must(v1.RestoreReleasedV2Artifact(&sf.Artifact{
		Header:              artifact.Header.With("version", 2),
		InheritedEventCount: artifact.InheritedEventCount,
		Events:              events,
	}, knownEventTypes, 3))
	return artifact, nil
}

// AssertV3EventAdmission refuses required predecessor PTC tags without
// interpreting native extension payloads.
func AssertV3EventAdmission(event sf.Event) error {
	typ := event.At("type")
	if (typ == "tool/code-dispatch-start" || typ == "tool/code-dispatch") && event.At("ignorable") != true {
		return sf.Unsupportedf("format v3 contains unknown event type %s at seq %s", sf.Stringify(typ), jsString(event.At("seq")))
	}
	return nil
}

func relationshipEvent(event sf.Event) sf.Event {
	switch eventType(event) {
	case "tool/ptc-dispatch-start":
		return event.With("type", "tool/code-dispatch-start")
	case "tool/ptc-dispatch":
		return event.With("type", "tool/code-dispatch")
	case "tool/code-dispatch-start", "tool/code-dispatch":
		check(AssertV3EventAdmission(event))
		return event.With("type", "v3/opaque-released-event")
	case "system/message":
		message := record(record(event.At("data"), "system data").At("message"), "system message")
		return event.With("type", "user/message", "data", message.With("role", "user"))
	}
	if eventType(event) != "tool/result" {
		return event
	}
	data := record(event.At("data"), "tool result")
	if sf.IsUndefined(data.At("error")) {
		return event
	}
	errObj := record(data.At("error"), "tool error")
	if errObj.At("code") != "TOOL_NOT_STARTED" {
		return event
	}
	message := record(data.At("message"), "tool message")
	source := record(message.At("source"), "tool source")
	callID := source.At("callId")
	if !isRepairIdentity(message.At("id"), callID) {
		return event
	}
	prefix := "interrupted-tool-result-" + callID.(string) + "-"
	return event.With("data", data.With("message", message.With("id", prefix+jsString(event.At("seq")))))
}
