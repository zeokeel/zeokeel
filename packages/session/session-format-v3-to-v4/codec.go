// Port of DSH packages/session/session-format-v3-to-v4/src/codec.ts.
//
// V4 framing with native tool-role admission and released physical rows.

package sessionformatv3tov4

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

// splitSideOrigin splits the V4-only `side` origin from a header, because the
// frozen V2 header codec admits only `subagent`. side is nil when absent.
func splitSideOrigin(header *sf.Object) (*sf.Object, *sf.Object) {
	if header.At("origin") == "side" {
		return header.Without("origin"), sf.NewObject("origin", "side")
	}
	return header, nil
}

// spreadSide applies `{ ...value, ...side, version: 4 }`.
func spreadSide(value, side *sf.Object, version int) *sf.Object {
	out := value.Clone()
	if side != nil {
		side.Range(func(k string, v sf.Value) bool { out.Set(k, v); return true })
	}
	out.Set("version", float64(version))
	return out
}

func physicalV2(value sf.Value) (sf.Header, *sf.Object, error) {
	o, ok := sf.AsObject(value)
	if !ok || !numEq(o.At("version"), 4) {
		return nil, nil, sf.Errorf("expected format v4 physical header")
	}
	header, side := splitSideOrigin(o)
	return header.With("version", 2), side, nil
}

// ReleasedV4Codec is the V4 physical encoder and decoder: it retains the
// released row framing while validating the native tool-role message directly.
type ReleasedV4Codec struct{}

// ReleasedV4SessionFormatCodec (`releasedV4SessionFormatCodec`) is the native
// V4 physical codec and current encoder.
var ReleasedV4SessionFormatCodec = &ReleasedV4Codec{}

var (
	_ sf.Codec          = (*ReleasedV4Codec)(nil)
	_ sf.CurrentEncoder = (*ReleasedV4Codec)(nil)
)

// Version returns 4.
func (*ReleasedV4Codec) Version() int { return 4 }

// DecodeHeader decodes one V4 physical header.
func (*ReleasedV4Codec) DecodeHeader(value sf.Value) (sf.Header, error) {
	header, side, err := physicalV2(value)
	if err != nil {
		return nil, err
	}
	decoded, err := releasedV2Codec.DecodeHeader(header)
	if err != nil {
		return nil, err
	}
	return spreadSide(decoded, side, 4), nil
}

// CreateDecoder creates one V4 row decoder over the released V2 framing.
func (*ReleasedV4Codec) CreateDecoder(value sf.Value, recovery sf.Recovery) (sf.ArtifactDecoder, error) {
	header, side, err := physicalV2(value)
	if err != nil {
		return nil, err
	}
	decoder, err := releasedV2Codec.CreateDecoder(header, recovery)
	if err != nil {
		return nil, err
	}
	return &v4Decoder{inner: decoder, header: spreadSide(decoder.Header(), side, 4)}, nil
}

type v4Decoder struct {
	inner  sf.ArtifactDecoder
	header sf.Header
}

func (d *v4Decoder) Header() sf.Header { return d.header }

func (d *v4Decoder) HeaderInheritedEventCount() sf.OptionalCount {
	return d.inner.HeaderInheritedEventCount()
}

func (d *v4Decoder) DecodeRow(row sf.Value, context sf.MigrationContext) error {
	if err := AssertV4RowAdmission(row, nil); err != nil {
		return err
	}
	return d.inner.DecodeRow(row, context)
}

func (d *v4Decoder) Finish(context sf.MigrationContext) (int, error) { return d.inner.Finish(context) }

// EncodeHeader encodes the V4 physical header record.
func (*ReleasedV4Codec) EncodeHeader(header sf.Header, inheritedEventCount int) (*sf.Object, error) {
	if err := AssertReleasedV4Header(header); err != nil {
		return nil, err
	}
	v2, side := splitSideOrigin(header)
	physical, err := releasedV2Codec.EncodeHeader(v2.With("version", 2), inheritedEventCount)
	if err != nil {
		return nil, err
	}
	return spreadSide(physical, side, 4), nil
}

// EncodeEvent encodes one V4 event record.
func (*ReleasedV4Codec) EncodeEvent(event sf.Event) (*sf.Object, error) {
	if sf.EventType(event) == "developer/message" && event.At("ignorable") == true {
		if err := AssertV4DeveloperData(event); err != nil {
			return nil, err
		}
		if err := AssertV4RetiredSyntax(event); err != nil {
			return nil, err
		}
	}
	if err := AssertV4RowAdmission(event, nil); err != nil {
		return nil, err
	}
	return releasedV2Codec.EncodeEvent(event)
}

// AssertV4RowAdmission applies native V4 admission before a scanner discards a
// recoverable suffix. Ignorable developer payloads require reader vocabulary;
// physical decoding defers them. A nil knownEventTypes means none supplied.
func AssertV4RowAdmission(row sf.Value, knownEventTypes map[string]bool) error {
	if r, ok := sf.AsObject(row); ok {
		if r.At("type") == "developer/message" && r.At("ignorable") == true && !knownEventTypes["developer/message"] {
			return nil
		}
		if err := AssertV4DeveloperData(r); err != nil {
			return err
		}
	}
	if err := AssertV4SourceRowAdmission(row); err != nil {
		return err
	}
	if err := AssertV4RetiredSyntax(row); err != nil {
		return err
	}
	if err := AssertV4SystemMessageFields(row); err != nil {
		return err
	}
	r, ok := sf.AsObject(row)
	if !ok || r.At("type") != "tool/result" {
		return nil
	}
	if err := AssertV4ToolResultMessage(r); err != nil {
		return err
	}
	return AssertV4ForkResult(r)
}
