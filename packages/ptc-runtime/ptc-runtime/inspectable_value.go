// Port of DSH packages/ptc-runtime/ptc-runtime/src/inspectable-value.ts.
//
// Structured binding values with host-authored text for explicit inspection.

package ptcruntime

// PtcInspectableValue is a binding result whose unchanged object or array
// displays the supplied text when inspected directly. Treat it as immutable.
type PtcInspectableValue struct {
	// Value is the JSON object or array delivered unchanged to the program.
	Value PtcJsonValue `json:"value"`
	// Text is shown by a direct inspection; empty text emits nothing.
	Text string `json:"text"`
}

// NewPtcInspectableValue associates an object or array with its
// host-authored inspection text.
func NewPtcInspectableValue(value PtcJsonValue, text string) *PtcInspectableValue {
	return &PtcInspectableValue{Value: value, Text: text}
}
