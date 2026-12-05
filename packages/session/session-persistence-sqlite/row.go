// Port of DSH packages/session/session-persistence-sqlite/src/row.ts.
//
// Event row encoding: one stored row per Session event. The envelope fields
// are columns, and `data` is JSON text or, for a large value under `zstd`
// compression, one Zstandard frame of that text. Each row names its own
// codec, so rows written under different settings decode alike.

package sessionpersistencesqlite

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/klauspost/compress/zstd"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// EventCompression is the physical `data` encoding selected by config.
type EventCompression string

// Compressions.
const (
	CompressionZstd EventCompression = "zstd"
	CompressionNone EventCompression = "none"
)

// Stored `events.codec` values; format constants, never reinterpreted.
const (
	EventCodecJSON       = 0
	EventCodecZstd       = 1
	EventCodecUnreadable = 255
)

// compressMinLength is the JSON text length (UTF-16 units) from which `data`
// is compressed.
const compressMinLength = 1024

var (
	encoderOnce sync.Once
	rowEncoder  *zstd.Encoder
	decoderOnce sync.Once
	rowDecoder  *zstd.Decoder
)

// zstdRowEncoder: level 3 with the content checksum (DSH ZSTD_OPTIONS).
func zstdRowEncoder() *zstd.Encoder {
	encoderOnce.Do(func() {
		rowEncoder, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(3)), zstd.WithEncoderCRC(true))
	})
	return rowEncoder
}

func zstdDecoder() *zstd.Decoder {
	decoderOnce.Do(func() {
		rowDecoder, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderMaxMemory(1<<30))
	})
	return rowDecoder
}

func zstdDecompress(data []byte) ([]byte, error) { return zstdDecoder().DecodeAll(data, nil) }

// eventRow is one event as bound to, or selected from, the `events` table
// without its Segment. Data is string for the JSON codec and []byte otherwise.
type eventRow struct {
	Seq        int64
	Type       string
	Time       int64
	SurfaceOp  any // string or nil
	SourceSeqs any // string or nil
	Ignorable  any // int64(1) or nil
	Codec      int64
	Data       any // string or []byte
}

func jsLength(s string) int { return len(utf16.Encode([]rune(s))) }

// encodeRow encodes one validated event envelope as a row.
func encodeRow(event *sf.Object, compression EventCompression) eventRow {
	text := sf.Stringify(event.At("data"))
	row := eventRow{Type: event.At("type").(string), Codec: EventCodecJSON, Data: text}
	seq, _ := sf.AsNumber(event.At("seq"))
	time, _ := sf.AsNumber(event.At("time"))
	row.Seq, row.Time = int64(seq), int64(time)
	if compression == CompressionZstd && jsLength(text) >= compressMinLength {
		utf8 := []byte(text)
		frame := zstdRowEncoder().EncodeAll(utf8, nil)
		if len(frame) < len(utf8) {
			row.Codec, row.Data = EventCodecZstd, frame
		}
	}
	if op := event.At("surfaceOp"); !sf.IsUndefined(op) {
		if s, ok := op.(string); ok {
			row.SurfaceOp = s
		} else {
			row.SurfaceOp = sf.Stringify(op)
		}
	}
	if seqs := event.At("sourceEventSeqs"); !sf.IsUndefined(seqs) {
		row.SourceSeqs = sf.Stringify(seqs)
	}
	if event.At("ignorable") == true {
		row.Ignorable = int64(1)
	}
	return row
}

// args returns the row's insert binds after segment_id: seq, type, time,
// surface_op, source_seqs, ignorable, codec, data.
func (r eventRow) args() []any {
	return []any{r.Seq, r.Type, r.Time, r.SurfaceOp, r.SourceSeqs, r.Ignorable, r.Codec, r.Data}
}

// parseEventRow validates the selected columns (DSH `eventRow` zod schema).
func parseEventRow(raw row) (eventRow, error) {
	var out eventRow
	seq, ok := raw.int("seq")
	if !ok || seq < 0 {
		return out, &zodIssue{"seq", "expected non-negative integer"}
	}
	typ, ok := raw["type"].(string)
	if !ok {
		return out, &zodIssue{"type", "expected string"}
	}
	t, ok := raw.int("time")
	if !ok {
		return out, &zodIssue{"time", "expected integer"}
	}
	out.Seq, out.Type, out.Time = seq, typ, t
	for _, column := range []string{"surface_op", "source_seqs"} {
		switch v := raw[column].(type) {
		case nil:
		case string:
			if column == "surface_op" {
				out.SurfaceOp = v
			} else {
				out.SourceSeqs = v
			}
		default:
			return out, &zodIssue{column, "expected string or null"}
		}
	}
	switch v := raw["ignorable"].(type) {
	case nil:
	case int64:
		if v != 1 {
			return out, &zodIssue{"ignorable", "invalid literal"}
		}
		out.Ignorable = v
	default:
		return out, &zodIssue{"ignorable", "invalid literal"}
	}
	codec, ok := raw.int("codec")
	if !ok {
		return out, &zodIssue{"codec", "expected integer"}
	}
	out.Codec = codec
	switch v := raw["data"].(type) {
	case string:
		out.Data = v
	case []byte:
		out.Data = v
	default:
		return out, &zodIssue{"data", "expected string or bytes"}
	}
	return out, nil
}

// decodeRow rebuilds the logical event JSON value of one stored row.
func decodeRow(r eventRow) (sf.Value, error) {
	var text string
	switch data := r.Data.(type) {
	case string:
		if r.Codec != EventCodecJSON {
			return nil, fmt.Errorf("SQLite event codec %d does not match its stored text", r.Codec)
		}
		text = data
	case []byte:
		if r.Codec != EventCodecZstd {
			return nil, fmt.Errorf("SQLite event codec %d does not match its stored bytes", r.Codec)
		}
		plain, err := zstdDecompress(data)
		if err != nil {
			return nil, err
		}
		text = string(plain)
	}
	data, err := sf.ParseJSON([]byte(text))
	if err != nil {
		return nil, err
	}
	out := sf.NewObject("type", r.Type, "seq", float64(r.Seq), "time", float64(r.Time), "data", data)
	if r.Ignorable != nil {
		out.Set("ignorable", true)
	}
	if s, ok := r.SourceSeqs.(string); ok {
		seqs, err := sf.ParseJSON([]byte(s))
		if err != nil {
			return nil, err
		}
		out.Set("sourceEventSeqs", seqs)
	}
	if s, ok := r.SurfaceOp.(string); ok {
		if strings.HasPrefix(s, "{") {
			op, err := sf.ParseJSON([]byte(s))
			if err != nil {
				return nil, err
			}
			out.Set("surfaceOp", op)
		} else {
			out.Set("surfaceOp", s)
		}
	}
	return out, nil
}
