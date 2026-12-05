// Go-only: the WHATWG Encoding Standard `TextDecoder` that DSH policy.ts
// relies on. Labels resolve through golang.org/x/text/encoding/htmlindex (the
// WHATWG label table); UTF-8 (fatal/replacement with streaming tail) and
// UTF-16LE/BE keep hand-written decoders for TextDecoder's fatal and BOM
// semantics, every other encoding decodes with x/text (see PARITY.md).

package webfetchhttp

import (
	"errors"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
)

// TextDecoder mirrors the fields of the DSH `TextDecoder` used here.
type TextDecoder struct {
	// Encoding is the WHATWG encoding name (`utf-8`, `windows-1252`, `gbk`, …).
	Encoding string
	// Fatal: invalid input fails instead of decoding to U+FFFD.
	Fatal bool

	legacy encoding.Encoding
}

// errDecode is the fatal decoding failure (DSH TypeError).
var errDecode = errors.New("The encoded data was not valid for encoding")

// NewTextDecoder resolves a WHATWG label (ASCII-whitespace trimmed,
// case-insensitive) like `new TextDecoder(label, { fatal })`. The
// "replacement" encoding's labels throw, as in Node.
func NewTextDecoder(label string, fatal bool) (*TextDecoder, error) {
	invalid := errors.New("The encoding label provided ('" + label + "') is invalid.")
	trimmed := strings.Trim(label, "\t\n\f\r ")
	if strings.TrimSpace(trimmed) != trimmed {
		return nil, invalid // htmlindex also trims non-ASCII whitespace
	}
	enc, err := htmlindex.Get(trimmed)
	if err != nil {
		return nil, invalid
	}
	name, err := htmlindex.Name(enc)
	if err != nil || name == "replacement" {
		return nil, invalid
	}
	d := &TextDecoder{Encoding: name, Fatal: fatal}
	switch name {
	case "utf-8", "utf-16le", "utf-16be", "windows-1252":
	default:
		d.legacy = enc
	}
	return d, nil
}

// Decode decodes data in one call. stream drops (instead of reporting) an
// incomplete trailing sequence, as a decoder never flushed would. A leading
// BOM is stripped.
func (d *TextDecoder) Decode(data []byte, stream bool) (string, error) {
	var out []rune
	var err error
	switch d.Encoding {
	case "utf-8":
		out, err = d.decodeUTF8(data, stream)
	case "utf-16le", "utf-16be":
		out, err = d.decodeUTF16(data, stream, d.Encoding == "utf-16be")
	case "windows-1252":
		out = make([]rune, 0, len(data))
		for _, b := range data {
			out = append(out, windows1252(b))
		}
	default:
		cm, ok := d.legacy.(*charmap.Charmap)
		if d.Encoding == "iso-8859-8-i" {
			cm, ok = charmap.ISO8859_8, true // same index, logical order
		}
		if ok {
			// Single-byte: x/text leaves bytes 0x80–0x9F that the WHATWG
			// index maps to C1 controls undefined.
			out := make([]rune, 0, len(data))
			for _, b := range data {
				r := cm.DecodeByte(b)
				if r == utf8.RuneError && b >= 0x80 && b <= 0x9F {
					r = rune(b)
				}
				out = append(out, r)
			}
			return string(out), nil
		}
		// x/text's WHATWG decoders replace malformed input with U+FFFD.
		decoded, err := d.legacy.NewDecoder().Bytes(data)
		if err != nil {
			return "", errDecode
		}
		return string(decoded), nil
	}
	if err != nil {
		return "", err
	}
	if len(out) > 0 && out[0] == 0xFEFF {
		out = out[1:]
	}
	return string(out), nil
}

func (d *TextDecoder) decodeUTF8(data []byte, stream bool) ([]rune, error) {
	out := make([]rune, 0, len(data))
	needed, seen := 0, 0
	var lower, upper byte = 0x80, 0xBF
	var cp rune
	for i := 0; i < len(data); i++ {
		b := data[i]
		if needed == 0 {
			switch {
			case b <= 0x7F:
				out = append(out, rune(b))
			case b >= 0xC2 && b <= 0xDF:
				needed, cp = 1, rune(b&0x1F)
			case b >= 0xE0 && b <= 0xEF:
				if b == 0xE0 {
					lower = 0xA0
				}
				if b == 0xED {
					upper = 0x9F
				}
				needed, cp = 2, rune(b&0x0F)
			case b >= 0xF0 && b <= 0xF4:
				if b == 0xF0 {
					lower = 0x90
				}
				if b == 0xF4 {
					upper = 0x8F
				}
				needed, cp = 3, rune(b&0x07)
			default:
				if d.Fatal {
					return nil, errDecode
				}
				out = append(out, utf8.RuneError)
			}
			continue
		}
		if b < lower || b > upper {
			cp, needed, seen, lower, upper = 0, 0, 0, 0x80, 0xBF
			if d.Fatal {
				return nil, errDecode
			}
			out = append(out, utf8.RuneError)
			i-- // reprocess this byte
			continue
		}
		lower, upper = 0x80, 0xBF
		cp = cp<<6 | rune(b&0x3F)
		seen++
		if seen == needed {
			out = append(out, cp)
			cp, needed, seen = 0, 0, 0
		}
	}
	if needed != 0 && !stream {
		if d.Fatal {
			return nil, errDecode
		}
		out = append(out, utf8.RuneError)
	}
	return out, nil
}

func (d *TextDecoder) decodeUTF16(data []byte, stream, bigEndian bool) ([]rune, error) {
	units := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if bigEndian {
			units = append(units, uint16(data[i])<<8|uint16(data[i+1]))
		} else {
			units = append(units, uint16(data[i+1])<<8|uint16(data[i]))
		}
	}
	out := make([]rune, 0, len(units))
	for i := 0; i < len(units); i++ {
		u := units[i]
		switch {
		case utf16.IsSurrogate(rune(u)) && u < 0xDC00 && i+1 < len(units) && units[i+1] >= 0xDC00 && units[i+1] <= 0xDFFF:
			out = append(out, utf16.DecodeRune(rune(u), rune(units[i+1])))
			i++
		case utf16.IsSurrogate(rune(u)):
			if u < 0xDC00 && i == len(units)-1 && (stream || len(data)%2 == 1) {
				// A trailing lead surrogate is still pending: dropped while
				// streaming, or one error together with an odd final byte.
				continue
			}
			if d.Fatal {
				return nil, errDecode
			}
			out = append(out, utf8.RuneError)
		default:
			out = append(out, rune(u))
		}
	}
	if len(data)%2 == 1 && !stream {
		if d.Fatal {
			return nil, errDecode
		}
		out = append(out, utf8.RuneError)
	}
	return out, nil
}

var windows1252High = [32]rune{
	0x20AC, 0x0081, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021, 0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x008D, 0x017D, 0x008F,
	0x0090, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014, 0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x009D, 0x017E, 0x0178,
}

func windows1252(b byte) rune {
	if b >= 0x80 && b <= 0x9F {
		return windows1252High[b-0x80]
	}
	return rune(b)
}
