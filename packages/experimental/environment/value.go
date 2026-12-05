// Port of the `node:v8` structured-clone encoding used by DSH
// packages/experimental/environment/src/protocol.ts (the `serialize` and
// `deserialize` calls) and src/types.ts (`EnvironmentValue`).
//
// DSH copies values with `v8.serialize`/`v8.deserialize`: binary, typed, and
// able to carry `undefined`, `Date`, `RegExp`, `Map`, `Set`, `ArrayBuffer`,
// typed arrays and errors. Go has no such API, so this file implements the
// same byte format directly, which keeps the wire bytes identical to DSH's.
//
// The format was derived from Node's own encoder (goldens in
// testdata/structured-clone.json and in value_test.go); the tags, the header
// version and the container terminators are exactly V8's. Deviations, each
// with its user-visible consequence in PARITY.md:
//   - object references ("^") and cycles are not encoded: a value that would
//     need one fails instead of being silently copied;
//   - BigInt ("Z") is not encoded (Go values carry no bigint); it is decoded
//     into a *big.Int when present;
//   - sparse arrays are decoded but always encoded dense.
package environment

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Value is one structured-clone value (DSH `EnvironmentValue`): `undefined`,
// null (Go nil), booleans, numbers, strings, arrays, objects, byte buffers,
// dates, regular expressions, maps, sets and errors.
//
// js-undefined is `sf.Undefined`; Go nil is JavaScript `null`.
type Value = any

// serializedHeaderVersion is V8's current ValueSerializer version, written as
// the 0xFF prefix byte followed by this varint.
const serializedHeaderVersion = 15

// maxCloneDepth bounds recursion so a self-referential value fails instead of
// exhausting the stack.
const maxCloneDepth = 512

// V8 serialization tags.
const (
	tagPadding         = '0'
	tagObjectReference = '^'
	tagUndefined       = '_'
	tagNull            = '0'
	tagTrue            = 'T'
	tagFalse           = 'F'
	tagInt32           = 'I'
	tagUint32          = 'U'
	tagDouble          = 'N'
	tagBigInt          = 'Z'
	tagUtf8String      = 'S'
	tagOneByteString   = '"'
	tagTwoByteString   = 'c'
	tagObject          = 'o'
	tagObjectEnd       = '{'
	tagArray           = 'A'
	tagDenseArrayEnd   = '$'
	tagSparseArray     = 'a'
	tagSparseArrayEnd  = '@'
	tagDate            = 'D'
	tagRegExp          = 'R'
	tagMap             = ';'
	tagMapEnd          = ':'
	tagSet             = '\''
	tagSetEnd          = ','
	tagArrayBuffer     = 'B'
	tagTypedArray      = '\\'
	tagError           = 'r'
	tagErrorMessage    = 'm'
	tagErrorStack      = 's'
	tagWasmModule      = 'w'
	tagHostObject      = 'h'
)

// Standard error names V8 writes as one byte after `kError`.
const (
	errorNameEval      = 'E'
	errorNameRange     = 'R'
	errorNameReference = 'F'
	errorNameSyntax    = 'S'
	errorNameType      = 'T'
	errorNameURI       = 'U'
)

// Typed-array element type ids V8 writes after `kTypedArray`, in its order.
const (
	typedInt8 = iota
	typedUint8
	typedUint8Clamped
	typedInt16
	typedUint16
	typedInt32
	typedUint32
	typedFloat32
	typedFloat64
	typedBigInt64
	typedBigUint64
)

// Typed array type names by id, as `Object.prototype.toString` names them.
var typedArrayNames = []string{
	"Int8Array", "Uint8Array", "Uint8ClampedArray", "Int16Array", "Uint16Array",
	"Int32Array", "Uint32Array", "Float32Array", "Float64Array", "BigInt64Array", "BigUint64Array",
}

// RegExp is a serialized regular expression (DSH `RegExp` values cross the
// connection as `node:v8` clones; Go carries the source and flags).
type RegExp struct {
	// Source is the pattern text.
	Source string
	// Flags are the JavaScript flag letters in their canonical order.
	Flags string
}

// String returns the literal form `/source/flags`.
func (r *RegExp) String() string {
	if r == nil {
		return "//"
	}
	return "/" + r.Source + "/" + r.Flags
}

// MapEntry is one key/value pair of a serialized Map.
type MapEntry struct {
	Key   Value
	Value Value
}

// MapValue is a serialized `Map`, preserving insertion order.
type MapValue struct {
	Entries []MapEntry
}

// SetValue is a serialized `Set`, preserving insertion order.
type SetValue struct {
	Values []Value
}

// ErrorValue is a serialized error: V8 keeps only the message and the stack,
// and (for the standard error classes) a one-byte name tag.
type ErrorValue struct {
	// Name is the error name; "" means the default `Error`.
	Name string
	// Message is the error message.
	Message string
	// Stack is the stack text.
	Stack string
}

// Error returns the message (the JavaScript `error.message`).
func (e *ErrorValue) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Serialize encodes v exactly as `v8.serialize(v)` would for the supported
// values.
func Serialize(v Value) ([]byte, error) {
	enc := &encoder{}
	enc.buf = append(enc.buf, 0xFF, serializedHeaderVersion)
	if err := enc.write(v, 0); err != nil {
		return nil, err
	}
	return enc.buf, nil
}

// Deserialize decodes one `v8.serialize` encoding.
func Deserialize(data []byte) (Value, error) {
	if len(data) < 2 || data[0] != 0xFF {
		return nil, fmt.Errorf("invalid serialized value: missing version header")
	}
	dec := &decoder{data: data, offset: 2}
	return dec.read(0)
}

type encoder struct {
	buf []byte
}

// couldNotClone is V8's DataCloneError message for an unsupported value.
func couldNotClone(v Value) error {
	return fmt.Errorf("%s could not be cloned.", jsTypeName(v))
}

func (e *encoder) write(v Value, depth int) error {
	if depth > maxCloneDepth {
		return fmt.Errorf("Maximum call stack size exceeded")
	}
	if sf.IsUndefined(v) {
		e.buf = append(e.buf, tagUndefined)
		return nil
	}
	switch value := v.(type) {
	case nil:
		e.buf = append(e.buf, tagNull)
	case bool:
		if value {
			e.buf = append(e.buf, tagTrue)
		} else {
			e.buf = append(e.buf, tagFalse)
		}
	case string:
		e.writeString(value)
	case float64:
		e.writeNumber(value)
	case float32:
		e.writeNumber(float64(value))
	case int:
		e.writeInt(int64(value))
	case int8:
		e.writeInt(int64(value))
	case int16:
		e.writeInt(int64(value))
	case int32:
		e.writeInt(int64(value))
	case int64:
		e.writeInt(value)
	case uint:
		e.writeUint(uint64(value))
	case uint8:
		e.writeInt(int64(value))
	case uint16:
		e.writeInt(int64(value))
	case uint32:
		e.writeUint(uint64(value))
	case uint64:
		e.writeUint(value)
	case []byte:
		e.buf = append(e.buf, tagTypedArray, typedUint8)
		e.writeVarint(uint64(len(value)))
		e.buf = append(e.buf, value...)
	case []Value:
		e.buf = append(e.buf, tagArray)
		e.writeVarint(uint64(len(value)))
		for _, item := range value {
			if err := e.write(item, depth+1); err != nil {
				return err
			}
		}
		e.buf = append(e.buf, tagDenseArrayEnd)
		e.writeVarint(0) // own non-index properties
		e.writeVarint(uint64(len(value)))
	case *Object:
		if err := e.writeObject(value, depth); err != nil {
			return err
		}
	case *sf.Object:
		converted := NewObject()
		if value != nil {
			value.Range(func(key string, item Value) bool {
				converted.Set(key, item)
				return true
			})
		}
		if err := e.writeObject(converted, depth); err != nil {
			return err
		}
	case map[string]Value:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		obj := NewObject()
		for _, key := range keys {
			obj.Set(key, value[key])
		}
		if err := e.writeObject(obj, depth); err != nil {
			return err
		}
	case time.Time:
		// A Date carries the raw 8-byte time value, without the double tag.
		e.buf = append(e.buf, tagDate)
		e.buf = appendRawDouble(e.buf, float64(value.UnixMilli()))
	case *RegExp:
		pattern := ""
		flags := ""
		if value != nil {
			pattern, flags = value.Source, value.Flags
		}
		e.buf = append(e.buf, tagRegExp)
		e.writeString(pattern)
		e.writeVarint(uint64(regExpFlagBits(flags)))
	case *MapValue:
		e.buf = append(e.buf, tagMap)
		count := 0
		if value != nil {
			for _, entry := range value.Entries {
				if err := e.write(entry.Key, depth+1); err != nil {
					return err
				}
				if err := e.write(entry.Value, depth+1); err != nil {
					return err
				}
				count++
			}
		}
		e.buf = append(e.buf, tagMapEnd)
		e.writeVarint(uint64(count * 2))
	case *SetValue:
		e.buf = append(e.buf, tagSet)
		count := 0
		if value != nil {
			for _, item := range value.Values {
				if err := e.write(item, depth+1); err != nil {
					return err
				}
				count++
			}
		}
		e.buf = append(e.buf, tagSetEnd)
		e.writeVarint(uint64(count))
	case *ErrorValue:
		e.buf = append(e.buf, tagError)
		switch value.Name {
		case "", "Error":
		case "EvalError":
			e.buf = append(e.buf, errorNameEval)
		case "RangeError":
			e.buf = append(e.buf, errorNameRange)
		case "ReferenceError":
			e.buf = append(e.buf, errorNameReference)
		case "SyntaxError":
			e.buf = append(e.buf, errorNameSyntax)
		case "TypeError":
			e.buf = append(e.buf, errorNameType)
		case "URIError":
			e.buf = append(e.buf, errorNameURI)
		default:
			// V8 keeps only the standard names; a custom name survives in the
			// stack text alone.
		}
		e.buf = append(e.buf, tagErrorMessage)
		e.writeString(value.Message)
		e.buf = append(e.buf, tagErrorStack)
		e.writeString(value.Stack)
	case error:
		e.buf = append(e.buf, tagError)
		e.buf = append(e.buf, tagErrorMessage)
		e.writeString(value.Error())
		e.buf = append(e.buf, tagErrorStack)
		e.writeString("")
	default:
		return couldNotClone(v)
	}
	return nil
}

func (e *encoder) writeObject(obj *Object, depth int) error {
	if obj == nil {
		e.buf = append(e.buf, tagObject, tagObjectEnd)
		e.writeVarint(0)
		return nil
	}
	e.buf = append(e.buf, tagObject)
	count := 0
	var writeErr error
	obj.Range(func(key string, value Value) bool {
		if index, ok := arrayIndexKey(key); ok {
			e.buf = append(e.buf, tagInt32)
			e.writeZigZag(int64(index))
		} else {
			e.writeString(key)
		}
		if err := e.write(value, depth+1); err != nil {
			writeErr = err
			return false
		}
		count++
		return true
	})
	if writeErr != nil {
		return writeErr
	}
	e.buf = append(e.buf, tagObjectEnd)
	e.writeVarint(uint64(count))
	return nil
}

func (e *encoder) writeNumber(f float64) {
	// V8 writes a number as Int32 when it is an integer in range, and as a
	// double otherwise; -0 keeps its sign and travels as a double.
	if f == math.Trunc(f) && f >= math.MinInt32 && f <= math.MaxInt32 && !(f == 0 && math.Signbit(f)) {
		e.buf = append(e.buf, tagInt32)
		e.writeZigZag(int64(f))
		return
	}
	e.writeDouble(f)
}

func (e *encoder) writeInt(v int64) {
	if v >= math.MinInt32 && v <= math.MaxInt32 {
		e.buf = append(e.buf, tagInt32)
		e.writeZigZag(v)
		return
	}
	e.writeDouble(float64(v))
}

func (e *encoder) writeUint(v uint64) {
	if v <= math.MaxInt32 {
		e.buf = append(e.buf, tagInt32)
		e.writeZigZag(int64(v))
		return
	}
	e.writeDouble(float64(v))
}

func (e *encoder) writeDouble(f float64) {
	e.buf = append(e.buf, tagDouble)
	e.buf = appendRawDouble(e.buf, f)
}

// appendRawDouble appends a double's little-endian bytes.
func appendRawDouble(buf []byte, f float64) []byte {
	var raw [8]byte
	binary.LittleEndian.PutUint64(raw[:], math.Float64bits(f))
	return append(buf, raw[:]...)
}

// writeString writes a one-byte (latin1) string when every code point fits,
// otherwise a two-byte (UTF-16) string, as V8 does.
func (e *encoder) writeString(s string) {
	latin1 := true
	for _, r := range s {
		if r > 0xFF {
			latin1 = false
			break
		}
	}
	if latin1 {
		// One-byte strings hold latin1 code points, one byte each.
		bytes := make([]byte, 0, len(s))
		for _, r := range s {
			bytes = append(bytes, byte(r))
		}
		e.buf = append(e.buf, tagOneByteString)
		e.writeVarint(uint64(len(bytes)))
		e.buf = append(e.buf, bytes...)
		return
	}
	units := utf16.Encode([]rune(s))
	e.buf = append(e.buf, tagTwoByteString)
	e.writeVarint(uint64(len(units) * 2))
	for _, unit := range units {
		e.buf = append(e.buf, byte(unit), byte(unit>>8))
	}
}

func (e *encoder) writeVarint(v uint64) {
	e.buf = binary.AppendUvarint(e.buf, v)
}

func (e *encoder) writeZigZag(v int64) {
	e.writeVarint(uint64(uint64(v<<1) ^ uint64(v>>63)))
}

// regExpFlagOrder is V8's bit-field order, measured from Node's encoder.
var regExpFlagOrder = []struct {
	flag string
	bit  int
}{
	{"g", 1}, {"i", 2}, {"m", 4}, {"y", 8}, {"u", 0x10}, {"s", 0x20}, {"d", 0x80},
}

// regExpCanonicalOrder is JavaScript's own flag order (`RegExp.prototype.flags`).
const regExpCanonicalOrder = "dgimsuy"

// regExpFlagBits maps flag letters to V8's bit field.
func regExpFlagBits(flags string) int {
	bits := 0
	for _, entry := range regExpFlagOrder {
		if strings.Contains(flags, entry.flag) {
			bits |= entry.bit
		}
	}
	return bits
}

// regExpFlags is the inverse of regExpFlagBits, rendered in JavaScript's
// canonical order.
func regExpFlags(bits int) string {
	var out strings.Builder
	for _, flag := range regExpCanonicalOrder {
		for _, entry := range regExpFlagOrder {
			if entry.flag == string(flag) && bits&entry.bit != 0 {
				out.WriteString(entry.flag)
			}
		}
	}
	return out.String()
}

type decoder struct {
	data   []byte
	offset int
}

func (d *decoder) read(depth int) (Value, error) {
	if depth > maxCloneDepth {
		return nil, fmt.Errorf("Maximum call stack size exceeded")
	}
	tag, err := d.readByte()
	if err != nil {
		return nil, err
	}
	switch tag {
	case tagUndefined:
		return sf.Undefined, nil
	case tagNull:
		return nil, nil
	case tagTrue:
		return true, nil
	case tagFalse:
		return false, nil
	case tagInt32:
		v, err := d.readZigZag()
		if err != nil {
			return nil, err
		}
		return float64(v), nil
	case tagUint32:
		v, err := d.readVarint()
		if err != nil {
			return nil, err
		}
		return float64(uint32(v)), nil
	case tagDouble:
		return d.readDouble()
	case tagBigInt:
		return d.readBigInt()
	case tagOneByteString:
		return d.readOneByteString()
	case tagTwoByteString:
		return d.readTwoByteString()
	case tagUtf8String:
		return d.readOneByteString()
	case tagDate:
		ms, err := d.readDoubleValue()
		if err != nil {
			return nil, err
		}
		return time.UnixMilli(int64(ms)).UTC(), nil
	case tagRegExp:
		pattern, err := d.readString()
		if err != nil {
			return nil, err
		}
		bits, err := d.readVarint()
		if err != nil {
			return nil, err
		}
		return &RegExp{Source: pattern, Flags: regExpFlags(int(bits))}, nil
	case tagArray:
		return d.readDenseArray(depth)
	case tagSparseArray:
		return d.readSparseArray(depth)
	case tagObject:
		return d.readObject(depth)
	case tagMap:
		return d.readMap(depth)
	case tagSet:
		return d.readSet(depth)
	case tagArrayBuffer:
		size, err := d.readVarint()
		if err != nil {
			return nil, err
		}
		return d.readBytes(int(size))
	case tagTypedArray:
		return d.readTypedArray()
	case tagError:
		return d.readError()
	case tagObjectReference:
		if _, err := d.readVarint(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("object references are not supported")
	default:
		return nil, fmt.Errorf("unsupported serialization tag %q", string(rune(tag)))
	}
}

func (d *decoder) readDenseArray(depth int) (Value, error) {
	length, err := d.readVarint()
	if err != nil {
		return nil, err
	}
	out := make([]Value, 0, length)
	for i := uint64(0); i < length; i++ {
		item, err := d.read(depth + 1)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if terminator, err := d.readByte(); err != nil {
		return nil, err
	} else if terminator != tagDenseArrayEnd {
		return nil, fmt.Errorf("invalid array serialization")
	}
	properties, err := d.readVarint()
	if err != nil {
		return nil, err
	}
	for i := uint64(0); i < properties; i++ {
		if _, err := d.read(depth + 1); err != nil {
			return nil, err
		}
		if _, err := d.read(depth + 1); err != nil {
			return nil, err
		}
	}
	if _, err := d.readVarint(); err != nil { // length again
		return nil, err
	}
	return out, nil
}

func (d *decoder) readSparseArray(depth int) (Value, error) {
	length, err := d.readVarint()
	if err != nil {
		return nil, err
	}
	out := make([]Value, length)
	for i := range out {
		out[i] = sf.Undefined
	}
	for {
		next, err := d.peekByte()
		if err != nil {
			return nil, err
		}
		if next == tagSparseArrayEnd {
			d.offset++
			break
		}
		index, err := d.read(depth + 1)
		if err != nil {
			return nil, err
		}
		item, err := d.read(depth + 1)
		if err != nil {
			return nil, err
		}
		position, ok := index.(float64)
		if ok && position >= 0 && int(position) < len(out) {
			out[int(position)] = item
		}
	}
	if _, err := d.readVarint(); err != nil {
		return nil, err
	}
	if _, err := d.readVarint(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *decoder) readObject(depth int) (Value, error) {
	obj := NewObject()
	for {
		next, err := d.peekByte()
		if err != nil {
			return nil, err
		}
		if next == tagObjectEnd {
			d.offset++
			// The terminator is followed by the own-member count.
			if _, err := d.readVarint(); err != nil {
				return nil, err
			}
			break
		}
		key, err := d.read(depth + 1)
		if err != nil {
			return nil, err
		}
		value, err := d.read(depth + 1)
		if err != nil {
			return nil, err
		}
		obj.Set(objectKeyString(key), value)
	}
	return obj, nil
}

func (d *decoder) readMap(depth int) (Value, error) {
	out := &MapValue{}
	for {
		next, err := d.peekByte()
		if err != nil {
			return nil, err
		}
		if next == tagMapEnd {
			d.offset++
			break
		}
		key, err := d.read(depth + 1)
		if err != nil {
			return nil, err
		}
		value, err := d.read(depth + 1)
		if err != nil {
			return nil, err
		}
		out.Entries = append(out.Entries, MapEntry{Key: key, Value: value})
	}
	if _, err := d.readVarint(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *decoder) readSet(depth int) (Value, error) {
	out := &SetValue{}
	for {
		next, err := d.peekByte()
		if err != nil {
			return nil, err
		}
		if next == tagSetEnd {
			d.offset++
			break
		}
		item, err := d.read(depth + 1)
		if err != nil {
			return nil, err
		}
		out.Values = append(out.Values, item)
	}
	if _, err := d.readVarint(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *decoder) readTypedArray() (Value, error) {
	element, err := d.readByte()
	if err != nil {
		return nil, err
	}
	size, err := d.readVarint()
	if err != nil {
		return nil, err
	}
	raw, err := d.readBytes(int(size))
	if err != nil {
		return nil, err
	}
	return decodeTypedArray(element, raw)
}

func (d *decoder) readError() (Value, error) {
	out := &ErrorValue{}
	next, err := d.peekByte()
	if err != nil {
		return nil, err
	}
	switch next {
	case errorNameEval:
		out.Name = "EvalError"
	case errorNameRange:
		out.Name = "RangeError"
	case errorNameReference:
		out.Name = "ReferenceError"
	case errorNameSyntax:
		out.Name = "SyntaxError"
	case errorNameType:
		out.Name = "TypeError"
	case errorNameURI:
		out.Name = "URIError"
	}
	if out.Name != "" {
		d.offset++
	}
	field, err := d.readByte()
	if err != nil {
		return nil, err
	}
	if field != tagErrorMessage {
		return nil, fmt.Errorf("invalid error serialization")
	}
	if out.Message, err = d.readString(); err != nil {
		return nil, err
	}
	field, err = d.readByte()
	if err != nil {
		return nil, err
	}
	if field != tagErrorStack {
		return nil, fmt.Errorf("invalid error serialization")
	}
	if out.Stack, err = d.readString(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *decoder) readBigInt() (Value, error) {
	// V8 writes the bit length, then the two's-complement little-endian bytes.
	bits, err := d.readVarint()
	if err != nil {
		return nil, err
	}
	negative := false
	if bits&1 != 0 {
		negative = true
		bits--
	}
	size := (bits + 1) / 8
	raw, err := d.readBytes(int(size))
	if err != nil {
		return nil, err
	}
	out := new(big.Int).SetBytes(reverseBytes(raw))
	if negative {
		out.Neg(out)
	}
	return out, nil
}

func (d *decoder) readDouble() (Value, error) {
	return d.readDoubleValue()
}

func (d *decoder) readDoubleValue() (float64, error) {
	raw, err := d.readBytes(8)
	if err != nil {
		return 0, err
	}
	return math.Float64frombits(binary.LittleEndian.Uint64(raw)), nil
}

func (d *decoder) readOneByteString() (string, error) {
	length, err := d.readVarint()
	if err != nil {
		return "", err
	}
	raw, err := d.readBytes(int(length))
	if err != nil {
		return "", err
	}
	out := make([]rune, len(raw))
	for i, b := range raw {
		out[i] = rune(b)
	}
	return string(out), nil
}

func (d *decoder) readTwoByteString() (string, error) {
	length, err := d.readVarint()
	if err != nil {
		return "", err
	}
	raw, err := d.readBytes(int(length))
	if err != nil {
		return "", err
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	return string(utf16.Decode(units)), nil
}

func (d *decoder) readString() (string, error) {
	tag, err := d.peekByte()
	if err != nil {
		return "", err
	}
	switch tag {
	case tagOneByteString, tagUtf8String:
		d.offset++
		return d.readOneByteString()
	case tagTwoByteString:
		d.offset++
		return d.readTwoByteString()
	default:
		return "", fmt.Errorf("expected a string, found tag %q", string(rune(tag)))
	}
}

func (d *decoder) readByte() (byte, error) {
	if d.offset >= len(d.data) {
		return 0, fmt.Errorf("unexpected end of serialized value")
	}
	b := d.data[d.offset]
	d.offset++
	return b, nil
}

func (d *decoder) peekByte() (byte, error) {
	if d.offset >= len(d.data) {
		return 0, fmt.Errorf("unexpected end of serialized value")
	}
	return d.data[d.offset], nil
}

func (d *decoder) readBytes(n int) ([]byte, error) {
	if n < 0 || d.offset+n > len(d.data) {
		return nil, fmt.Errorf("unexpected end of serialized value")
	}
	// Copy: callers keep the bytes after the frame buffer is reused.
	out := make([]byte, n)
	copy(out, d.data[d.offset:d.offset+n])
	d.offset += n
	return out, nil
}

func (d *decoder) readVarint() (uint64, error) {
	value, read := binary.Uvarint(d.data[d.offset:])
	if read <= 0 {
		return 0, fmt.Errorf("invalid varint in serialized value")
	}
	d.offset += read
	return value, nil
}

func (d *decoder) readZigZag() (int64, error) {
	value, err := d.readVarint()
	if err != nil {
		return 0, err
	}
	return int64(value>>1) ^ -int64(value&1), nil
}

// decodeTypedArray reinterprets raw little-endian bytes as the element type.
func decodeTypedArray(element byte, raw []byte) (Value, error) {
	switch int(element) {
	case typedInt8, typedUint8, typedUint8Clamped:
		return raw, nil
	case typedInt16, typedUint16:
		out := make([]float64, len(raw)/2)
		for i := range out {
			unit := binary.LittleEndian.Uint16(raw[i*2:])
			if element == typedInt16 {
				out[i] = float64(int16(unit))
			} else {
				out[i] = float64(unit)
			}
		}
		return out, nil
	case typedInt32, typedUint32:
		out := make([]float64, len(raw)/4)
		for i := range out {
			unit := binary.LittleEndian.Uint32(raw[i*4:])
			if element == typedInt32 {
				out[i] = float64(int32(unit))
			} else {
				out[i] = float64(unit)
			}
		}
		return out, nil
	case typedFloat32:
		out := make([]float64, len(raw)/4)
		for i := range out {
			out[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:])))
		}
		return out, nil
	case typedFloat64:
		out := make([]float64, len(raw)/8)
		for i := range out {
			out[i] = math.Float64frombits(binary.LittleEndian.Uint64(raw[i*8:]))
		}
		return out, nil
	default:
		if int(element) < len(typedArrayNames) {
			return nil, fmt.Errorf("%s values are not supported", typedArrayNames[element])
		}
		return nil, fmt.Errorf("unknown typed array element type %d", element)
	}
}

func reverseBytes(in []byte) []byte {
	out := make([]byte, len(in))
	for i, b := range in {
		out[len(in)-1-i] = b
	}
	return out
}

// objectKeyString renders a serialized object key: V8 writes canonical array
// indices as Int32 and everything else as a string.
func objectKeyString(key Value) string {
	switch value := key.(type) {
	case string:
		return value
	case float64:
		if value == math.Trunc(value) {
			return fmt.Sprintf("%d", int64(value))
		}
		return fmt.Sprint(value)
	default:
		return fmt.Sprint(key)
	}
}

// arrayIndexKey reports a canonical array-index property name, which V8
// serializes as an integer key.
func arrayIndexKey(key string) (uint64, bool) {
	if key == "" || key == "0" {
		return 0, key == "0"
	}
	if key[0] == '0' {
		return 0, false
	}
	var value uint64
	for i := 0; i < len(key); i++ {
		char := key[i]
		if char < '0' || char > '9' {
			return 0, false
		}
		value = value*10 + uint64(char-'0')
		if value > 4294967294 {
			return 0, false
		}
	}
	return value, true
}

// jsTypeName renders a Go value's class name for messages.
func jsTypeName(v Value) string {
	switch v.(type) {
	case []Value:
		return "Array"
	case []byte:
		return "Uint8Array"
	case *Object, *sf.Object, map[string]Value:
		return "Object"
	case time.Time:
		return "Date"
	case *RegExp:
		return "RegExp"
	case *MapValue:
		return "Map"
	case *SetValue:
		return "Set"
	case *ErrorValue, error:
		return "Error"
	default:
		return "Object"
	}
}
