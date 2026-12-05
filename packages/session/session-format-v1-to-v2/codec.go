// Port of DSH packages/session/session-format-v1-to-v2/src/codec.ts.

package sessionformatv1tov2

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var (
	codecHeaderRequired = []string{"type", "version", "id", "createdAt", "isSeeded", "delegationDepth"}
	codecHeaderOptional = []string{"cwd", "parentSession", "origin", "agentPreset"}
	codecEventRequired  = []string{"type", "seq", "time", "data"}
	codecEventOptional  = []string{"ignorable", "sourceEventSeqs", "surfaceOp"}
	codecEventKeys      = set(append(append([]string{}, codecEventRequired...), codecEventOptional...)...)
)

// ReleasedV2Codec is the frozen physical JSON codec (and current encoder) for released v2.
type ReleasedV2Codec struct{}

// ReleasedV2SessionFormatCodec is the frozen physical JSON codec for released v2.
var ReleasedV2SessionFormatCodec = &ReleasedV2Codec{}

var (
	_ sf.Codec          = (*ReleasedV2Codec)(nil)
	_ sf.CurrentEncoder = (*ReleasedV2Codec)(nil)
)

// Version returns 2.
func (*ReleasedV2Codec) Version() int { return 2 }

// DecodeHeader decodes one released-v2 physical header.
func (*ReleasedV2Codec) DecodeHeader(value sf.Value) (h sf.Header, err error) {
	defer catch(&err)
	return decodePhysicalHeader(value), nil
}

// CreateDecoder creates one row-at-a-time released-v2 decoder.
func (*ReleasedV2Codec) CreateDecoder(headerValue sf.Value, recovery sf.Recovery) (d sf.ArtifactDecoder, err error) {
	defer catch(&err)
	return &v2Decoder{header: decodePhysicalHeader(headerValue), recovery: recovery}, nil
}

// EncodeHeader encodes the released-v2 physical header record.
func (*ReleasedV2Codec) EncodeHeader(header sf.Header, inheritedEventCount int) (o *sf.Object, err error) {
	defer catch(&err)
	return encodeHeader(header, inheritedEventCount), nil
}

// EncodeEvent encodes one released-v2 event record.
func (*ReleasedV2Codec) EncodeEvent(event sf.Event) (*sf.Object, error) {
	return encodeSourceEventRanges(event), nil
}

func decodePhysicalHeader(value sf.Value) sf.Header {
	snapshot := must(sf.SnapshotSessionFormatJson(value, "released v2 physical header"))
	record := jsonRecord(snapshot, "released v2 physical header")
	exactKeys(record, codecHeaderRequired, codecHeaderOptional, "released v2 physical header")
	if !sf.StrictEqual(record.At("type"), "session") || !sf.StrictEqual(record.At("version"), 2) {
		throw(sf.Errorf("expected released v2 physical Session header"))
	}
	if _, ok := record.At("id").(string); !ok {
		throw(sf.Errorf("released v2 header id must be a string"))
	}
	createdAt := must(sf.SessionFormatCount(record.At("createdAt"), "released v2 header createdAt"))
	delegationDepth := must(sf.SessionFormatCount(record.At("delegationDepth"), "released v2 header delegationDepth"))
	if _, ok := record.At("isSeeded").(bool); !ok {
		throw(sf.Errorf("released v2 header isSeeded must be boolean"))
	}
	for _, key := range []string{"cwd", "parentSession", "agentPreset"} {
		if v := record.At(key); !sf.IsUndefined(v) {
			if _, ok := v.(string); !ok {
				throw(sf.Errorf("released v2 header %s must be a string", key))
			}
		}
	}
	if v := record.At("origin"); !sf.IsUndefined(v) && v != "subagent" {
		throw(sf.Errorf(`released v2 header origin must be "subagent"`))
	}
	header := sf.NewObject(
		"version", 2,
		"id", record.At("id"),
		"createdAt", createdAt,
		"cwd", record.At("cwd"),
		"parentSession", record.At("parentSession"),
		"isSeeded", record.At("isSeeded"),
		"origin", record.At("origin"),
		"delegationDepth", delegationDepth,
		"agentPreset", record.At("agentPreset"),
	)
	snap := must(sf.SnapshotSessionFormatJson(header, "released v2 logical header")).(*sf.Object)
	check(AssertReleasedV2Header(snap))
	return snap
}

type v2Decoder struct {
	header              sf.Header
	recovery            sf.Recovery
	rowIndex            int
	eventCount          int
	inheritedEventCount sf.OptionalCount
	issue               error
}

func (d *v2Decoder) Header() sf.Header                           { return d.header }
func (d *v2Decoder) HeaderInheritedEventCount() sf.OptionalCount { return sf.UnknownCount }

func (d *v2Decoder) DecodeRow(value sf.Value, context sf.MigrationContext) error {
	currentRow := d.rowIndex
	d.rowIndex++
	event, err := func() (e sf.Event, err error) {
		defer catch(&err)
		return decodeEvent(value, currentRow), nil
	}()
	if err != nil {
		if !sf.IsSessionFormatError(err) {
			err = &sf.Error{Message: sf.Errorf("released v2 row %d is malformed", currentRow).Message, Cause: err}
		}
		if d.recovery == sf.RecoveryStrict {
			return err
		}
		if d.issue == nil {
			d.issue = err
		}
		return nil
	}
	if d.issue != nil {
		if sf.StrictEqual(event.At("type"), "turn/end") {
			return d.issue
		}
		return nil
	}
	if !sf.StrictEqual(event.At("seq"), float64(d.eventCount)) {
		gap := sf.Errorf("released v2 row %d has seq gap (expected %d, got %s)", currentRow, d.eventCount, jsString(event.At("seq")))
		if d.recovery == sf.RecoveryStrict {
			return gap
		}
		d.issue = gap
		if sf.StrictEqual(event.At("type"), "turn/end") {
			return d.issue
		}
		return nil
	}
	d.eventCount++
	if sf.StrictEqual(event.At("type"), "session/end-seed") {
		data, err := func() (o *sf.Object, err error) {
			defer catch(&err)
			return jsonRecord(event.At("data"), "session/end-seed "+jsString(event.At("seq"))+" data"), nil
		}()
		if err != nil {
			return err
		}
		if sf.StrictEqual(data.At("inherited"), true) {
			d.inheritedEventCount = sf.Count(sf.EventSeq(event))
		}
	}
	return context.EmitEvent(event)
}

func (d *v2Decoder) Finish(sf.MigrationContext) (int, error) {
	seeded, _ := d.header.At("isSeeded").(bool)
	if seeded && !d.inheritedEventCount.Known {
		return 0, sf.Errorf("released v2 seeded Session lacks an inherited end-seed marker")
	}
	if !seeded && d.inheritedEventCount.Known {
		return 0, sf.Errorf("released v2 unseeded Session contains an inherited end-seed marker")
	}
	return d.inheritedEventCount.Value, nil
}

func decodeEvent(value sf.Value, rowIndex int) sf.Event {
	record := jsonRecord(value, sf.Errorf("released v2 row %d", rowIndex).Message)
	for _, key := range codecEventRequired {
		if !record.Has(key) {
			throw(sf.Errorf("released v2 row %d lacks required field %s", rowIndex, key))
		}
	}
	for _, key := range record.Keys() {
		if !codecEventKeys[key] {
			throw(sf.Errorf("released v2 row %d has unexpected field %s", rowIndex, key))
		}
	}
	if _, ok := record.At("type").(string); !ok {
		throw(sf.Errorf("released v2 row %d type must be a string", rowIndex))
	}
	must(sf.SessionFormatSafeInteger(record.At("time"), sf.Errorf("released v2 row %d time", rowIndex).Message))
	if v := record.At("ignorable"); !sf.IsUndefined(v) && v != true {
		throw(sf.Errorf("released v2 row %d ignorable must be true when present", rowIndex))
	}
	if sf.IsUndefined(record.At("sourceEventSeqs")) {
		return record
	}
	seq := must(sf.SessionFormatCount(record.At("seq"), sf.Errorf("released v2 row %d seq", rowIndex).Message))
	return record.With("sourceEventSeqs", decodeSeqRanges(record.At("sourceEventSeqs"), seq))
}

func encodeHeader(header sf.Header, inheritedEventCount int) *sf.Object {
	check(AssertReleasedV2Header(header))
	cut := must(sf.SessionFormatCount(float64(inheritedEventCount), "format v2 inherited event count"))
	if header.At("isSeeded") != true && cut != 0 {
		throw(sf.Errorf("unseeded format v2 Session has inherited events"))
	}
	return sf.NewObject(
		"type", "session",
		"version", 2,
		"id", header.At("id"),
		"createdAt", header.At("createdAt"),
		"cwd", header.At("cwd"),
		"parentSession", header.At("parentSession"),
		"isSeeded", header.At("isSeeded"),
		"origin", header.At("origin"),
		"delegationDepth", header.At("delegationDepth"),
		"agentPreset", header.At("agentPreset"),
	)
}

func encodeSourceEventRanges(event sf.Event) *sf.Object {
	sources := event.At("sourceEventSeqs")
	if sf.IsUndefined(sources) {
		return event
	}
	values, _ := sf.AsArray(sources)
	return event.With("sourceEventSeqs", encodeSeqRanges(values))
}

func decodeSeqRanges(value sf.Value, maxEntries int) []sf.Value {
	entries, ok := sf.AsArray(value)
	if !ok {
		throw(sf.Errorf("sourceEventSeqs must be an array"))
	}
	output := []int{}
	hasRange := false
	for _, entry := range entries {
		pair, isArray := sf.AsArray(entry)
		if !isArray {
			output = append(output, must(sf.SessionFormatCount(entry, "sourceEventSeqs member")))
			continue
		}
		if len(pair) != 2 {
			throw(sf.Errorf("sourceEventSeqs range must be a [start, end] pair"))
		}
		start := must(sf.SessionFormatCount(pair[0], "sourceEventSeqs range start"))
		end := must(sf.SessionFormatCount(pair[1], "sourceEventSeqs range end"))
		if start > end || end >= maxEntries || end-start+1 > maxEntries-len(output) {
			throw(sf.Errorf("sourceEventSeqs range exceeds its event seq"))
		}
		for current := start; current <= end; current++ {
			output = append(output, current)
		}
		hasRange = true
	}
	seen := map[int]bool{}
	for _, source := range output {
		if source >= maxEntries || seen[source] {
			throw(sf.Errorf("sourceEventSeqs ranges must contain unique earlier seqs"))
		}
		seen[source] = true
	}
	if hasRange {
		for i := 1; i < len(output); i++ {
			if output[i] <= output[i-1] {
				throw(sf.Errorf("sourceEventSeqs ranges must be strictly increasing"))
			}
		}
	}
	out := make([]sf.Value, len(output))
	for i, v := range output {
		out[i] = float64(v)
	}
	return out
}

func encodeSeqRanges(values []sf.Value) []sf.Value {
	for i := 1; i < len(values); i++ {
		if num(values[i]) <= num(values[i-1]) {
			return append([]sf.Value{}, values...)
		}
	}
	output := []sf.Value{}
	for index := 0; index < len(values); {
		start := num(values[index])
		end := start
		for index+1 < len(values) && sf.StrictEqual(values[index+1], end+1) {
			index++
			end++
		}
		if end-start >= 2 {
			output = append(output, []sf.Value{start, end})
		} else {
			output = append(output, start)
		}
		if end-start == 1 {
			output = append(output, end)
		}
		index++
	}
	return output
}

func jsonRecord(value sf.Value, label string) *sf.Object {
	o, ok := sf.AsObject(value)
	if !ok {
		throw(sf.Errorf("%s must be an object", label))
	}
	return o
}

func exactKeys(record *sf.Object, required, optional []string, label string) {
	allowed := set(append(append([]string{}, required...), optional...)...)
	for _, key := range required {
		if !record.Has(key) {
			throw(sf.Errorf("%s lacks %s", label, key))
		}
	}
	for _, key := range record.Keys() {
		if !allowed[key] {
			throw(sf.Errorf("%s has unexpected field %s", label, key))
		}
	}
}
