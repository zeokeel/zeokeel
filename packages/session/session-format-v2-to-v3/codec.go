// Port of DSH packages/session/session-format-v2-to-v3/src/codec.ts.
//
// V3 framing with hard structural admission and recoverable canonical event validation.

package sessionformatv2tov3

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v1 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
)

// ReleasedV3Codec is the V3 codec: it validates structural rows before recovery
// and logical envelopes after source-event range decoding.
type ReleasedV3Codec struct{}

// ReleasedV3SessionFormatCodec is the released-v3 physical codec and encoder.
var ReleasedV3SessionFormatCodec = &ReleasedV3Codec{}

var (
	_ sf.Codec          = (*ReleasedV3Codec)(nil)
	_ sf.CurrentEncoder = (*ReleasedV3Codec)(nil)
)

// Version returns 3.
func (*ReleasedV3Codec) Version() int { return 3 }

// DecodeHeader decodes one released-v3 physical header.
func (*ReleasedV3Codec) DecodeHeader(value sf.Value) (h sf.Header, err error) {
	defer catch(&err)
	header := must(v1.ReleasedV2SessionFormatCodec.DecodeHeader(v2PhysicalHeader(value)))
	return header.With("version", 3), nil
}

// CreateDecoder creates one row-at-a-time released-v3 decoder.
func (*ReleasedV3Codec) CreateDecoder(value sf.Value, recovery sf.Recovery) (d sf.ArtifactDecoder, err error) {
	defer catch(&err)
	decoder := must(v1.ReleasedV2SessionFormatCodec.CreateDecoder(v2PhysicalHeader(value), recovery))
	return &v3Decoder{inner: decoder, header: decoder.Header().With("version", 3), recovery: recovery}, nil
}

// EncodeHeader encodes the released-v3 physical header record.
func (*ReleasedV3Codec) EncodeHeader(header sf.Header, inheritedEventCount int) (*sf.Object, error) {
	if err := AssertReleasedV3Header(header); err != nil {
		return nil, err
	}
	encoded, err := v1.ReleasedV2SessionFormatCodec.EncodeHeader(header.With("version", 2), inheritedEventCount)
	if err != nil {
		return nil, err
	}
	return encoded.With("version", 3), nil
}

// EncodeEvent encodes one released-v3 event record.
func (*ReleasedV3Codec) EncodeEvent(event sf.Event) (o *sf.Object, err error) {
	defer catch(&err)
	check(AssertV3EventAdmission(event))
	assertV3Event(event, nil)
	return must(v1.ReleasedV2SessionFormatCodec.EncodeEvent(event)), nil
}

type v3Decoder struct {
	inner                sf.ArtifactDecoder
	header               sf.Header
	recovery             sf.Recovery
	issue                error
	acceptedInheritedCut sf.OptionalCount
}

func (d *v3Decoder) Header() sf.Header { return d.header }
func (d *v3Decoder) HeaderInheritedEventCount() sf.OptionalCount {
	return d.inner.HeaderInheritedEventCount()
}

type v3RowContext struct {
	decoder *v3Decoder
	context sf.MigrationContext
}

func (c *v3RowContext) EmitRun(run sf.EventRun) error { return c.context.EmitRun(run) }

func (c *v3RowContext) EmitEvent(event sf.Event) error {
	d := c.decoder
	if err := AssertV3EventAdmission(event); err != nil {
		return err
	}
	if d.issue == nil {
		if err := func() (err error) {
			defer catch(&err)
			assertV3Event(event, nil)
			return nil
		}(); err != nil {
			if d.recovery == sf.RecoveryStrict {
				return err
			}
			d.issue = err
		}
	}
	if d.issue != nil {
		if event.At("type") == "turn/end" {
			return d.issue
		}
		return nil
	}
	if event.At("type") == "session/end-seed" {
		if data, ok := sf.AsObject(event.At("data")); ok && data.At("inherited") == true {
			d.acceptedInheritedCut = sf.Count(sf.EventSeq(event))
		}
	}
	return c.context.EmitEvent(event)
}

func (d *v3Decoder) DecodeRow(row sf.Value, context sf.MigrationContext) error {
	if err := AssertV3RowAdmission(row); err != nil {
		return err
	}
	return d.inner.DecodeRow(row, &v3RowContext{decoder: d, context: context})
}

func (d *v3Decoder) Finish(context sf.MigrationContext) (int, error) {
	if d.issue == nil {
		return d.inner.Finish(context)
	}
	seeded := d.inner.Header().At("isSeeded") == true
	if seeded && !d.acceptedInheritedCut.Known {
		return 0, sf.Errorf("format v3 seeded Session lacks an accepted inherited end-seed marker")
	}
	if !seeded && d.acceptedInheritedCut.Known {
		return 0, sf.Errorf("format v3 unseeded Session contains an inherited end-seed marker")
	}
	return d.acceptedInheritedCut.Value, nil
}

// AssertV3RowAdmission validates owned V3 admission rules before a scanner or
// codec can discard a recoverable tail. It checks only identified structural
// payloads; physical source-event ranges still belong to decoding.
func AssertV3RowAdmission(row sf.Value) (err error) {
	defer catch(&err)
	assertV3StructuralRow(row)
	if o, ok := sf.AsObject(row); ok {
		check(AssertV3EventAdmission(o))
	}
	return nil
}

func v2PhysicalHeader(value sf.Value) sf.Header {
	header := must(sf.SnapshotSessionFormatJson(value, "format v3 physical header"))
	o, ok := sf.AsObject(header)
	if !ok || !sf.StrictEqual(o.At("version"), 3) {
		throw(sf.Errorf("expected format v3 physical Session header"))
	}
	return o.With("version", 2)
}
