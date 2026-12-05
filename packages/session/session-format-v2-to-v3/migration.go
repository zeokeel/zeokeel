// Port of DSH packages/session/session-format-v2-to-v3/src/migration.ts.
//
// Streaming system-prompt promotion followed by canonical V3 envelope conversion.

package sessionformatv2tov3

import (
	"crypto/sha256"
	"encoding/hex"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v1 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
)

// SessionFormatV2ToV3 promotes system prompts, remaps audited references, and
// canonicalizes envelopes and PTC vocabulary.
var SessionFormatV2ToV3 = sf.MustDefineSessionFormatMigration(&sf.Migration{
	Name:        "@deepseek-ai/dsh-session-format-v2-to-v3",
	FromVersion: 2,
	ToVersion:   3,
	MigrateHeader: func(header sf.Header) (sf.Header, error) {
		if err := v1.AssertReleasedV2Header(header); err != nil {
			return nil, err
		}
		out := header.With("version", 3)
		if header.At("agentPreset") == "code" {
			out.Set("agentPreset", "ptc")
		}
		return out, nil
	},
	CreateStage: func(input sf.MigrationStageInput) (sf.MigrationStage, error) {
		return newReleasedV2ToV3Stage(input)
	},
	ValidateTargetHeader: AssertReleasedV3Header,
})

type releasedV2ToV3Stage struct {
	input                     sf.MigrationStageInput
	headerInheritedEventCount sf.OptionalCount
	mapping                   []int
	originalIDs               map[string]bool
	generatedIDs              map[string]bool
	targetSeq                 int
	sourceCut                 sf.OptionalCount
	targetCut                 sf.OptionalCount
	lastForeignDeliverySeq    sf.OptionalCount
	step                      *stepCoordinates
	head                      sf.OptionalCount
	prompt                    string
}

type stepCoordinates struct{ turn, step sf.Value }

func newReleasedV2ToV3Stage(input sf.MigrationStageInput) (*releasedV2ToV3Stage, error) {
	if err := v1.AssertReleasedV2Header(input.SourceHeader); err != nil {
		return nil, err
	}
	s := &releasedV2ToV3Stage{input: input, originalIDs: map[string]bool{}, generatedIDs: map[string]bool{}}
	if input.SourceHeader.At("isSeeded") != true {
		s.sourceCut = sf.Count(0)
		s.targetCut = sf.Count(0)
		s.headerInheritedEventCount = sf.Count(0)
	}
	return s, nil
}

func (s *releasedV2ToV3Stage) HeaderInheritedEventCount() sf.OptionalCount {
	return s.headerInheritedEventCount
}

func (s *releasedV2ToV3Stage) TransformEvent(event sf.Event, context sf.MigrationContext) (err error) {
	defer catch(&err)
	if !sf.StrictEqual(event.At("seq"), float64(len(s.mapping))) {
		throw(sf.Errorf("format v2 source events must be dense"))
	}
	assertEvent(event, 2)
	s.observeMessageIDs(event)
	source := event
	typ := eventType(event)
	data := record(event.At("data"), typ)
	if typ == "request/header" {
		full := record(data.At("header"), "request header")
		prompt, _ := full.At("system").(string)
		header := full.Without("system")
		if prompt != s.prompt {
			s.emitSystem(prompt, event, context)
		}
		source = event.With("data", data.With("header", header))
	}
	if surfaceTypes[typ] && !s.head.Known {
		throw(sf.Unsupportedf("format v2 surface before first step cannot acquire a system head without changing chronology"))
	}
	seq := sf.EventSeq(event)
	if typ == "session/end-seed" && data.At("inherited") == true {
		if s.input.SourceHeader.At("isSeeded") != true {
			throw(sf.Errorf("format v2 unseeded Session contains an inherited end-seed marker"))
		}
		s.sourceCut = sf.Count(seq)
		s.targetCut = sf.Count(s.targetSeq)
	}
	if typ == "session-log-deepseek/delivery-accepted" {
		if sf.StrictEqual(data.At("sessionFormatVersion"), 3) {
			throw(sf.Errorf("format v2 delivery marker claims target format v3"))
		}
		if sf.StrictEqual(data.At("sessionFormatVersion"), 2) && !sf.StrictEqual(data.At("sessionId"), s.input.SourceHeader.At("id")) {
			s.lastForeignDeliverySeq = sf.Count(seq)
		}
	}
	target := remapEvent(source, s.targetSeq, s.mapping)
	s.mapping = append(s.mapping, s.targetSeq)
	s.targetSeq++
	check(context.EmitEvent(canonicalizeTransformedEvent(renamePtcEvent(target))))
	if typ == "step/start" {
		s.step = &stepCoordinates{turn: data.At("turn"), step: data.At("step")}
		if !s.head.Known {
			s.emitSystem("", event, context)
		}
	} else if typ == "step/end" || typ == "turn/end" {
		s.step = nil
	}
	return nil
}

func (s *releasedV2ToV3Stage) TransformRun(run sf.EventRun, context sf.MigrationContext) error {
	for event := range run.Expand() {
		if err := s.TransformEvent(event, context); err != nil {
			return err
		}
	}
	return nil
}

func (s *releasedV2ToV3Stage) Finish(sf.MigrationContext) (int, error) {
	cut, err := sf.SessionFormatCount(s.sourceCut.AsValue(), "format v2 inherited end-seed marker")
	if err != nil {
		return 0, err
	}
	if s.input.SourceInheritedEventCount.Known && s.input.SourceInheritedEventCount.Value != cut {
		return 0, sf.Errorf("format v2 inherited end-seed marker disagrees with its source cut")
	}
	if s.lastForeignDeliverySeq.Known &&
		(sf.IsUndefined(s.input.SourceHeader.At("parentSession")) || s.lastForeignDeliverySeq.Value >= cut) {
		return 0, sf.Errorf("current-generation delivery marker names the wrong Session")
	}
	return sf.SessionFormatCount(s.targetCut.AsValue(), "format v3 inherited event count")
}

func (s *releasedV2ToV3Stage) observeMessageIDs(event sf.Event) {
	data := record(event.At("data"), eventType(event))
	var messages []sf.Value
	switch eventType(event) {
	case "user/message":
		messages = []sf.Value{data}
	case "assistant/message", "tool/result":
		messages = []sf.Value{record(data.At("message"), "message")}
	case "agent/inbox/spliced":
		messages, _ = sf.AsArray(data.At("inserted"))
	case "session/title-llm-request":
		messages, _ = sf.AsArray(data.At("messages"))
	}
	for _, message := range messages {
		m, _ := sf.AsObject(message)
		id, _ := m.At("id").(string)
		if s.generatedIDs[id] {
			throw(sf.Unsupportedf("source message id collides with a generated system message id"))
		}
		s.originalIDs[id] = true
	}
}

func (s *releasedV2ToV3Stage) emitSystem(prompt string, anchor sf.Event, context sf.MigrationContext) {
	if s.step == nil {
		throw(sf.Unsupportedf("format v2 changed request prompt outside an open step cannot retain source chronology"))
	}
	identity := sf.Stringify(sf.Arr("session-format-v2-to-v3", s.input.SourceHeader.At("id"), anchor.At("seq"), anchor.At("type")))
	sum := sha256.Sum256([]byte(identity))
	id := "v2-to-v3-system-" + hex.EncodeToString(sum[:])
	if s.originalIDs[id] || s.generatedIDs[id] {
		throw(sf.Unsupportedf("generated system message id collides with an existing message id"))
	}
	s.generatedIDs[id] = true
	seq := s.targetSeq
	s.targetSeq++
	content := []sf.Value{}
	if prompt != "" {
		content = []sf.Value{sf.NewObject("type", "text", "text", prompt)}
	}
	event := sf.NewObject(
		"type", "system/message", "seq", seq, "time", anchor.At("time"),
		"data", sf.NewObject(
			"turn", s.step.turn, "step", s.step.step,
			"message", sf.NewObject(
				"id", id,
				"role", "system", "source", sf.NewObject("kind", "plugin", "plugin", "@deepseek-ai/dsh-system-prompt"),
				"content", content,
			),
		),
	)
	if !s.head.Known {
		event.Set("surfaceOp", "append")
	} else {
		event.Set("surfaceOp", sf.NewObject("op", "replace", "start", s.head.Value, "end", s.head.Value))
		event.Set("sourceEventSeqs", sf.Arr(s.head.Value))
	}
	check(context.EmitEvent(canonicalizeTransformedEvent(event)))
	s.head = sf.Count(seq)
	s.prompt = prompt
}

// renamePtcEvent renames retired code-mode vocabulary; source admission
// precedes renaming, so these payloads have exact audited fields.
func renamePtcEvent(event sf.Event) sf.Event {
	switch eventType(event) {
	case "agent-preset/selected":
		data, _ := sf.AsObject(event.At("data"))
		if data.At("agentPreset") == "code" {
			return event.With("data", data.With("agentPreset", "ptc"))
		}
		return event
	case "tool/code-dispatch-start":
		return event.With("type", "tool/ptc-dispatch-start")
	case "tool/code-dispatch":
		return event.With("type", "tool/ptc-dispatch")
	case "user/message":
		data, _ := sf.AsObject(event.At("data"))
		renamed := renameMessageSource(data)
		if renamed == data {
			return event
		}
		return event.With("data", renamed)
	case "agent/inbox/spliced", "session/title-llm-request":
		data, _ := sf.AsObject(event.At("data"))
		key := "messages"
		if eventType(event) == "agent/inbox/spliced" {
			key = "inserted"
		}
		messages, _ := sf.AsArray(data.At(key))
		renamed := make([]sf.Value, len(messages))
		same := true
		for i, message := range messages {
			m, _ := sf.AsObject(message)
			r := renameMessageSource(m)
			renamed[i] = r
			if r != m {
				same = false
			}
		}
		if same {
			return event
		}
		return event.With("data", data.With(key, renamed))
	}
	return event
}

func renameMessageSource(message *sf.Object) *sf.Object {
	source, _ := sf.AsObject(message.At("source"))
	if source.At("kind") != "plugin" || source.At("plugin") != "tools-code-mode" {
		return message
	}
	return message.With("source", source.With("plugin", "tools-ptc"))
}
