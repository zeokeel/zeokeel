// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/output-ledger.ts.
//
// Combined byte accounting for retained program output.

package ptcruntimenode

import (
	"bytes"
	"encoding/json"
	"math"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// marshalJS serializes like JSON.stringify (no HTML escaping, no newline).
func marshalJS(value any) []byte {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
}

// entryBytes measures a text entry or an image descriptor against the
// remaining JSON-byte budget.
func entryBytes(entry ptcruntime.PtcOutput, available float64) (int, bool) {
	if entry.Type == "text" {
		return JsonStringBytesUpTo(entry.Text, available)
	}
	size := len(marshalJS(entry))
	if float64(size) > available {
		return 0, false
	}
	return size, true
}

// OutputLedger is one run's combined outer-output ledger; binding values
// never enter it.
type OutputLedger struct {
	maxBytes float64
	bytes    int
	entries  int
	// Truncated records that output was dropped.
	Truncated bool
}

// NewOutputLedger starts a ledger whose JSON output array starts as `[]`.
func NewOutputLedger(maxBytes float64) *OutputLedger {
	return &OutputLedger{maxBytes: maxBytes, bytes: 2}
}

// Admit admits one ordered text or image entry against the combined output budget.
func (l *OutputLedger) Admit(entry ptcruntime.PtcOutput, sink *[]ptcruntime.PtcOutput) bool {
	if l.Truncated {
		return false
	}
	separator := 0
	if l.entries > 0 {
		separator = 1
	}
	remaining := l.maxBytes - float64(l.bytes) - float64(separator)
	size, ok := entryBytes(entry, remaining)
	if !ok {
		l.Truncated = true
		if entry.Type == "text" {
			if prefix := TruncateJsonStringBytes(entry.Text, remaining); prefix != "" {
				*sink = append(*sink, ptcruntime.PtcOutput{Type: "text", Text: prefix})
			}
		}
		return false
	}
	l.bytes += size + separator
	l.entries++
	*sink = append(*sink, entry)
	return true
}

// Success finalizes a successful absent-or-JSON completion against the combined cap.
func (l *OutputLedger) Success(output []ptcruntime.PtcOutput, value any, hasValue bool) ptcruntime.PtcRunResult {
	valueBytes := 0
	if hasValue {
		size, ok := JsonValueBytesUpTo(value, l.maxBytes-2)
		if !ok {
			return l.Failure(output, ptcruntime.PtcRunFailure{Kind: "output-limit", Message: "completion value exceeded " + formatJSNumber(l.maxBytes) + " bytes"})
		}
		valueBytes = size
	}
	result := l.retain(output, valueBytes)
	if hasValue {
		result.Value, result.HasValue = value, true
	}
	return result
}

// Failure prioritizes the terminal diagnostic without changing its failure kind.
func (l *OutputLedger) Failure(output []ptcruntime.PtcOutput, failure ptcruntime.PtcRunFailure) ptcruntime.PtcRunResult {
	message := TruncateJsonStringBytes(failure.Message, l.maxBytes-2)
	if message != failure.Message {
		l.Truncated = true
	}
	size, _ := JsonStringBytesUpTo(message, math.MaxFloat64)
	result := l.retain(output, size)
	result.Error = &ptcruntime.PtcRunFailure{Kind: failure.Kind, Message: message}
	return result
}

// retain keeps an ordered prefix after reserving bytes for the completion or diagnostic.
func (l *OutputLedger) retain(output []ptcruntime.PtcOutput, terminalBytes int) ptcruntime.PtcRunResult {
	retained := []ptcruntime.PtcOutput{}
	ledger := NewOutputLedger(l.maxBytes - float64(terminalBytes))
	for _, entry := range output {
		if !ledger.Admit(entry, &retained) {
			break
		}
	}
	l.Truncated = l.Truncated || ledger.Truncated
	return ptcruntime.PtcRunResult{Output: retained, OutputTruncated: l.Truncated}
}
