// Port of DSH packages/session/session-format-v2-to-v3/src/references.ts.
//
// Explicit local-coordinate remapping; captured generations and owner-local
// counters remain opaque.

package sessionformatv2tov3

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

// remapEvent remaps only audited same-artifact references, preserving IDs and
// embedded model input.
func remapEvent(event sf.Event, seq int, mapping []int) sf.Event {
	eventSeq := num(event.At("seq"))
	one := func(value sf.Value) float64 {
		source := must(sf.SessionFormatCount(value, "source event reference"))
		if float64(source) >= eventSeq || source >= len(mapping) {
			throw(sf.Errorf("reference must name an earlier source event"))
		}
		return float64(mapping[source])
	}
	list := func(value sf.Value) []sf.Value {
		values, ok := sf.AsArray(value)
		if !ok {
			throw(sf.Errorf("sequence references must be an array"))
		}
		out := make([]sf.Value, len(values))
		for i, v := range values {
			out[i] = one(v)
		}
		return out
	}
	rangeOf := func(value sf.Value) *sf.Object {
		source := record(value, "sequence range")
		return source.With("start", one(source.At("start")), "end", one(source.At("end")))
	}
	data := record(event.At("data"), jsString(event.At("type")))
	switch event.At("type") {
	case "command/done":
		if !sf.IsUndefined(data.At("sourceEventSeq")) {
			data = data.With("sourceEventSeq", one(data.At("sourceEventSeq")))
		}
	case "compaction/summary", "compaction/prune":
		data = data.With("shadowedRange", rangeOf(data.At("shadowedRange")), "shadowedSeqs", list(data.At("shadowedSeqs")))
	case "session/title", "session/title-llm-request":
		data = data.With("messageSeqs", list(data.At("messageSeqs")))
	}
	out := event.With("seq", seq, "data", data)
	if v := event.At("sourceEventSeqs"); !sf.IsUndefined(v) {
		out.Set("sourceEventSeqs", list(v))
	}
	if v := event.At("surfaceOp"); !sf.IsUndefined(v) && v != "append" {
		out.Set("surfaceOp", rangeOf(v))
	}
	return out
}
