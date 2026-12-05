// Port of DSH packages/llm/token-meter/src/measurement-projection.ts.
//
// Fixed-size recovery facts; positional attachment prices remain a rebuildable
// cache. The unit is host-only (no client view) and keeps its first failed
// position so measure() reports that original error without blocking
// unrelated projection units.

package tokenmeter

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// stepCoordinates is the `{turn, step}` pair as recorded: DSH keeps whatever
// numbers the event carried, so the fields are float64 (not int).
type stepCoordinates struct {
	Turn float64 `json:"turn"`
	Step float64 `json:"step"`
}

// MeasurementStep is the open `step/start` coordinates. DSH keeps whatever
// numbers the event carried, so the fields are float64.
type MeasurementStep struct {
	Turn float64 `json:"turn"`
	Step float64 `json:"step"`
}

// MeasurementAnchor is the latest successful call's usage facts: one header
// reference, the assistant message price, and the provider usage when the
// header reference exists.
type MeasurementAnchor struct {
	HeaderSeq       *session.SessionSeq `json:"headerSeq"`
	AssistantTokens float64             `json:"assistantTokens"`
	Usage           json.RawMessage     `json:"usage"`
}

// MeasurementState is one header reference, one open step, and the latest
// successful call's usage facts.
type MeasurementState struct {
	HeaderSeq  *session.SessionSeq `json:"headerSeq"`
	StepStart  *MeasurementStep    `json:"stepStart"`
	Anchor     *MeasurementAnchor  `json:"anchor"`
	InvalidSeq *session.SessionSeq `json:"invalidSeq"`
}

// measurementStateSchema validates a persisted measurement row the way DSH's
// strict zod schema does: exact member set, nullable references, safe-integer
// seqs and any-number step coordinates.
func measurementStateSchema(raw json.RawMessage) (*MeasurementState, error) {
	fields, err := strictObject(raw, "headerSeq", "stepStart", "anchor", "invalidSeq")
	if err != nil {
		return nil, err
	}
	state := &MeasurementState{}
	if state.HeaderSeq, err = nullableSeq(fields["headerSeq"], "headerSeq"); err != nil {
		return nil, err
	}
	if state.InvalidSeq, err = nullableSeq(fields["invalidSeq"], "invalidSeq"); err != nil {
		return nil, err
	}
	if step, ok := fields["stepStart"]; ok && !isJSONNull(step) {
		stepFields, err := strictObject(step, "turn", "step")
		if err != nil {
			return nil, fmt.Errorf("stepStart: %w", err)
		}
		value := &MeasurementStep{}
		if value.Turn, err = anyNumber(stepFields["turn"], "stepStart.turn"); err != nil {
			return nil, err
		}
		if value.Step, err = anyNumber(stepFields["step"], "stepStart.step"); err != nil {
			return nil, err
		}
		state.StepStart = value
	}
	if anchor, ok := fields["anchor"]; ok && !isJSONNull(anchor) {
		anchorFields, err := strictObject(anchor, "headerSeq", "assistantTokens", "usage")
		if err != nil {
			return nil, fmt.Errorf("anchor: %w", err)
		}
		value := &MeasurementAnchor{}
		if value.HeaderSeq, err = nullableSeq(anchorFields["headerSeq"], "anchor.headerSeq"); err != nil {
			return nil, err
		}
		if value.AssistantTokens, err = anyNumber(anchorFields["assistantTokens"], "anchor.assistantTokens"); err != nil {
			return nil, err
		}
		usage, ok := anchorFields["usage"]
		if !ok {
			return nil, errors.New("anchor: usage is required")
		}
		if !isJSONNull(usage) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(usage, &fields); err != nil {
				return nil, errors.New("anchor.usage must be an object or null")
			}
			value.Usage = append(json.RawMessage(nil), usage...)
		}
		state.Anchor = value
	}
	return state, nil
}

// strictObject decodes raw into its members and rejects any other member.
func strictObject(raw json.RawMessage, keys ...string) (map[string]json.RawMessage, error) {
	if raw == nil {
		return nil, errors.New("expected an object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("expected an object: %w", err)
	}
	allowed := make(map[string]bool, len(keys))
	for _, key := range keys {
		allowed[key] = true
	}
	for key := range fields {
		if !allowed[key] {
			return nil, fmt.Errorf("unrecognized key %q", key)
		}
	}
	return fields, nil
}

func isJSONNull(raw json.RawMessage) bool { return string(raw) == "null" }

// nullableSeq decodes `seq | null`; an absent member is an error.
func nullableSeq(raw json.RawMessage, label string) (*session.SessionSeq, error) {
	if raw == nil {
		return nil, fmt.Errorf("%s is required", label)
	}
	if isJSONNull(raw) {
		return nil, nil
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err != nil ||
		number < 0 || number != math.Trunc(number) || number > session.MaxSafeInteger {
		return nil, fmt.Errorf("%s must be a non-negative safe integer", label)
	}
	seq := session.SessionSeq(number)
	return &seq, nil
}

// anyNumber decodes a JSON number (DSH `z.number()`: any finite number).
func anyNumber(raw json.RawMessage, label string) (float64, error) {
	if raw == nil {
		return 0, fmt.Errorf("%s is required", label)
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err != nil {
		return 0, fmt.Errorf("%s must be a number", label)
	}
	return number, nil
}

// AdvanceMeasurement advances one measurement prefix without mutating its
// previous state; it returns the same pointer when the event is not the unit's.
func AdvanceMeasurement(state *MeasurementState, event session.SessionEvent) (*MeasurementState, error) {
	switch event.Type {
	case session.EventRequestHeader:
		// DSH's canonicalHeader() validates and normalizes; the Go fold only
		// needs the event to carry a decodable envelope here.
		if _, err := decodeHeaderValue(dataMember(event, "header")); err != nil {
			return nil, err
		}
		next := *state
		seq := event.Seq
		next.HeaderSeq = &seq
		return &next, nil
	case session.EventStepStart:
		data, err := session.DecodeData[stepCoordinates](event)
		if err != nil {
			return nil, err
		}
		if state.StepStart != nil {
			return nil, fmt.Errorf(
				"token meter: step/start at seq %d arrived before turn %v/step %v ended",
				event.Seq, state.StepStart.Turn, state.StepStart.Step,
			)
		}
		next := *state
		next.StepStart = &MeasurementStep{Turn: data.Turn, Step: data.Step}
		return &next, nil
	case session.EventStepEnd:
		data, err := session.DecodeData[stepCoordinates](event)
		if err != nil {
			return nil, err
		}
		if state.StepStart == nil ||
			state.StepStart.Turn != data.Turn ||
			state.StepStart.Step != data.Step {
			return nil, fmt.Errorf("token meter: step/end at seq %d has no matching step/start event", event.Seq)
		}
		next := *state
		next.StepStart = nil
		return &next, nil
	case session.EventAssistantMessage:
		// Only the attempt coordinates and the recorded usage are measurement
		// facts; the message stream is assembled lazily below so a malformed
		// stream fails here rather than in a full payload decode.
		data, err := session.DecodeData[attemptCoordinates](event)
		if err != nil {
			return nil, err
		}
		if state.StepStart == nil ||
			state.StepStart.Turn != float64(data.Turn) ||
			state.StepStart.Step != float64(data.Step) {
			return nil, fmt.Errorf("token meter: assistant/message at seq %d has no matching step/start event", event.Seq)
		}
		assistantTokens := 0
		usage := rawMember(event, "usage")
		if usage != nil && state.HeaderSeq != nil {
			// DSH's zod schema keeps an unrecognized stream record and the
			// assembler throws; Go's record decoder rejects it, so the same
			// assembler error is raised from the raw record here.
			assembler, err := assembleLenient(event)
			if err != nil {
				return nil, err
			}
			content, err := assembler.Blocks()
			if err != nil {
				return nil, err
			}
			if len(content) > 0 {
				assistantTokens = EstimateContent(content) + RoleOverhead
			}
		} else if message := session.DeriveEventMessage(event, nil); message != nil {
			assistantTokens = EstimateMessage(*message)
		}
		next := *state
		next.Anchor = &MeasurementAnchor{HeaderSeq: state.HeaderSeq, AssistantTokens: float64(assistantTokens), Usage: usage}
		return &next, nil
	default:
		return state, nil
	}
}

// MeasurementProjectionDefinition is the host-only measurement facts unit,
// independent of session and surface length.
var MeasurementProjectionDefinition = sp.ProjectionDefinition[*MeasurementState]{
	Key:          KeyTokenMeasurement,
	StateVersion: 2,
	StateSchema:  measurementStateSchema,
	Init: func(session.SessionHeader, session.SessionLogOffset) *MeasurementState {
		return &MeasurementState{}
	},
	Apply: func(state *MeasurementState, event session.SessionEvent) *MeasurementState {
		if state == nil {
			state = &MeasurementState{}
		}
		if state.InvalidSeq != nil {
			return state
		}
		next, err := AdvanceMeasurement(state, event)
		if err != nil {
			failed := *state
			seq := event.Seq
			failed.InvalidSeq = &seq
			return &failed
		}
		return next
	},
}

// assembleLenient assembles the durable stream, reporting an unrecognized
// record with the assembler's own error message.
func assembleLenient(event session.SessionEvent) (*llm.BlockAssembler, error) {
	raw := dataMember(event, "stream")
	list, ok := sf.AsArray(raw)
	if !ok {
		return llm.AssembleAssistantStream(nil, nil)
	}
	records := make([]llm.AssistantStreamRecord, 0, len(list))
	for _, entry := range list {
		var record llm.AssistantStreamRecord
		encoded, err := sf.MarshalJS(entry)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(encoded, &record); err != nil {
			kind := ""
			if object, ok := sf.AsObject(entry); ok {
				if name, ok := object.At("type").(string); ok {
					kind = name
				}
			}
			quoted, _ := json.Marshal(kind)
			return nil, fmt.Errorf("unreachable variant in assembleAssistantStream: %s", quoted)
		}
		records = append(records, record)
	}
	return llm.AssembleAssistantStream(records, nil)
}
