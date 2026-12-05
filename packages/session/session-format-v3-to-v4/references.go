// Port of DSH packages/session/session-format-v3-to-v4/src/references.ts.
//
// Remap released V3 local event references after interrupted-turn insertion.

package sessionformatv3tov4

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

func referenceContainer(value sf.Value) (*sf.Object, error) {
	o, ok := sf.AsObject(value)
	if !ok {
		return nil, sf.Errorf("V3 event reference container must be an object")
	}
	return o, nil
}

// RemapV3References remaps first-party local references, retaining
// generation-qualified captures and numeric payloads. Unchanged events retain
// their identity.
func RemapV3References(event sf.Event, seq int, mapping []int) (sf.Event, error) {
	eventSeq := sf.EventSeq(event)
	if numEq(event.At("seq"), seq) {
		return event, nil
	}
	reference := func(value sf.Value) (sf.Value, error) {
		source, err := sf.SessionFormatCount(value, "V3 source event reference")
		if err != nil {
			return nil, err
		}
		if source >= eventSeq || source >= len(mapping) {
			return nil, sf.Errorf("V3 reference must name an earlier source event")
		}
		return float64(mapping[source]), nil
	}
	references := func(value sf.Value) (sf.Value, error) {
		arr, ok := sf.AsArray(value)
		if !ok {
			return nil, sf.Errorf("V3 event references must be an array")
		}
		out := make([]sf.Value, len(arr))
		for i, it := range arr {
			r, err := reference(it)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	}
	data := event.At("data")
	switch sf.EventType(event) {
	case "command/done":
		source, err := referenceContainer(data)
		if err != nil {
			return nil, err
		}
		if !sf.IsUndefined(source.At("sourceEventSeq")) {
			r, err := reference(source.At("sourceEventSeq"))
			if err != nil {
				return nil, err
			}
			data = source.With("sourceEventSeq", r)
		}
	case "compaction/summary", "compaction/prune":
		source, err := referenceContainer(data)
		if err != nil {
			return nil, err
		}
		rng, err := referenceContainer(source.At("shadowedRange"))
		if err != nil {
			return nil, err
		}
		start, err := reference(rng.At("start"))
		if err != nil {
			return nil, err
		}
		end, err := reference(rng.At("end"))
		if err != nil {
			return nil, err
		}
		seqs, err := references(source.At("shadowedSeqs"))
		if err != nil {
			return nil, err
		}
		data = source.With("shadowedRange", rng.With("start", start, "end", end), "shadowedSeqs", seqs)
	case "session/title", "session/title-llm-request":
		source, err := referenceContainer(data)
		if err != nil {
			return nil, err
		}
		seqs, err := references(source.At("messageSeqs"))
		if err != nil {
			return nil, err
		}
		data = source.With("messageSeqs", seqs)
	case "image/offload":
		source, err := referenceContainer(data)
		if err != nil {
			return nil, err
		}
		targets, ok := sf.AsArray(source.At("targets"))
		if !ok {
			return nil, sf.Errorf("V3 image offload targets must be an array")
		}
		mapped := make([]sf.Value, len(targets))
		for i, value := range targets {
			target, err := referenceContainer(value)
			if err != nil {
				return nil, err
			}
			r, err := reference(target.At("seq"))
			if err != nil {
				return nil, err
			}
			mapped[i] = target.With("seq", r)
		}
		data = source.With("targets", mapped)
	}
	surface := event.At("surfaceOp")
	var rng *sf.Object
	if !sf.IsUndefined(surface) && surface != "append" {
		var err error
		if rng, err = referenceContainer(surface); err != nil {
			return nil, err
		}
	}
	result := event.With("seq", seq, "data", data)
	if !sf.IsUndefined(event.At("sourceEventSeqs")) {
		seqs, err := references(event.At("sourceEventSeqs"))
		if err != nil {
			return nil, err
		}
		result.Set("sourceEventSeqs", seqs)
	}
	if rng != nil {
		start, err := reference(rng.At("startSeq"))
		if err != nil {
			return nil, err
		}
		end, err := reference(rng.At("endSeq"))
		if err != nil {
			return nil, err
		}
		result.Set("surfaceOp", rng.With("startSeq", start, "endSeq", end))
	}
	return result, nil
}
