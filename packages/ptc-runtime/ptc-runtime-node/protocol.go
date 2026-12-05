// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/protocol.ts.
//
// Typed methods shared by the host and its co-shipped Node execution process
// (the embedded bootstrap), and validation of untrusted program results.

package ptcruntimenode

import (
	"bytes"
	"encoding/json"
	"errors"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// PROGRAM_PROTOCOL_VERSION is the wire revision required before the host
// dispatches program code.
const PROGRAM_PROTOCOL_VERSION = 5

// BindingResult is one binding's JSON value and optional host-authored inspection text.
type BindingResult struct {
	// Value is flat lossless JSON data returned to the program.
	Value PtcJsonWire `json:"value"`
	// Inspection is direct inspection text for an unchanged object or array.
	Inspection *string `json:"inspection,omitempty"`
}

// ProgramNamespace is one injected binding global.
type ProgramNamespace struct {
	Global     string                           `json:"global"`
	Names      []string                         `json:"names"`
	ErrorClass *ptcruntime.PtcBindingErrorClass `json:"errorClass,omitempty"`
}

// ProgramBootData is the input for one program; host functions remain in the
// parent process.
type ProgramBootData struct {
	// Code is type-stripped JavaScript source.
	Code string `json:"code"`
	// Initialization is environment initialization, supplied only until the
	// Host accepts initialized().
	Initialization *string `json:"initialization,omitempty"`
	// ProgramFormat is the evaluation syntax.
	ProgramFormat ptcruntime.PtcProgramFormat `json:"programFormat,omitempty"`
	// RetainsState says whether the host will reuse this process after the evaluation.
	RetainsState bool `json:"retainsState"`
	// DiscardCompletion awaits successful completion without serializing its value.
	DiscardCompletion bool `json:"discardCompletion"`
	// Namespaces are the globals and callable names injected into the program.
	Namespaces []ProgramNamespace `json:"namespaces"`
	// MaxOutputBytes is the combined serialized output and completion or diagnostic budget.
	MaxOutputBytes float64 `json:"maxOutputBytes"`
}

// ProgramResult is a decoded program completion; logs are delivered
// separately before it.
type ProgramResult struct {
	Value           ptcruntime.PtcJsonValue
	HasValue        bool
	Error           *ptcruntime.PtcRunFailure
	OutputTruncated bool
}

// ReadProgramResult decodes a remote run result without trusting
// model-written control traffic. Malformed envelopes return a protocol error.
func ReadProgramResult(raw json.RawMessage) (ProgramResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ProgramResult{}, errors.New("invalid program result")
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return ProgramResult{}, errors.New("invalid program result")
	}
	var result ProgramResult
	if rawTruncated, ok := envelope["outputTruncated"]; ok {
		var truncated any
		_ = json.Unmarshal(rawTruncated, &truncated)
		flag, isBool := truncated.(bool)
		if !isBool {
			return ProgramResult{}, errors.New("invalid program result")
		}
		result.OutputTruncated = flag
	}
	if rawError, ok := envelope["error"]; ok {
		var failure map[string]any
		if json.Unmarshal(rawError, &failure) != nil || failure == nil {
			return ProgramResult{}, errors.New("invalid terminal error")
		}
		message, isString := failure["message"].(string)
		kind, _ := failure["kind"].(string)
		if !isString || (kind != "exception" && kind != "invalid-output" && kind != "output-limit") {
			return ProgramResult{}, errors.New("invalid terminal error")
		}
		result.Error = &ptcruntime.PtcRunFailure{Kind: kind, Message: message}
		return result, nil
	}
	rawValue, ok := envelope["value"]
	if !ok {
		return result, nil
	}
	value, valid := DecodePtcJsonWire(rawValue, nil)
	if !valid {
		result.Error = &ptcruntime.PtcRunFailure{Kind: "invalid-output", Message: "program completion must be lossless JSON"}
		return result, nil
	}
	result.Value, result.HasValue = value, true
	return result, nil
}
