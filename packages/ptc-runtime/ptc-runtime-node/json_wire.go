// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/json-wire.ts (host half).
//
// Lossless-JSON snapshots and the flat pre-order wire shared with the
// embedded bootstrap. JavaScript prototype and realm checks have no Go
// counterpart: the Go host validates the Go shapes a binding may return
// (nil, bool, finite non-negative-zero numbers, strings, slices, and
// string-keyed maps) instead. Go maps are unordered, so object keys cross the
// wire in sorted order.

package ptcruntimenode

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"sort"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// PtcImageWire is one registered image crossing the program control channel.
type PtcImageWire struct {
	Kind         string `json:"kind"`
	ID           string `json:"id"`
	AttachmentID string `json:"attachmentId"`
	Path         string `json:"path"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
}

type arrayWireToken struct {
	Kind   string `json:"kind"`
	Length int    `json:"length"`
}

type objectWireToken struct {
	Kind string   `json:"kind"`
	Keys []string `json:"keys"`
}

// PtcJsonWire is a pre-order, bounded-depth transport for one lossless JSON
// value: container markers and scalar leaves share one flat token array.
type PtcJsonWire = []any

// SnapshotPtcJsonValue validates and detaches one process-boundary value.
// isImage recognizes host-issued binding images kept as leaves. It returns
// false when the value is not lossless JSON (non-finite or negative-zero
// numbers, cycles, unsupported types).
func SnapshotPtcJsonValue(value any, isImage func(any) bool) (ptcruntime.PtcJsonValue, bool) {
	active := map[uintptr]bool{}
	var visit func(value any) (any, bool)
	visit = func(value any) (any, bool) {
		switch v := value.(type) {
		case nil:
			return nil, true
		case bool, string:
			return v, true
		case json.Number:
			number, err := v.Float64()
			if err != nil || !finiteNumber(number) {
				return nil, false
			}
			return number, true
		}
		if isImage != nil && isImage(value) {
			return value, true
		}
		rv := reflect.ValueOf(value)
		switch rv.Kind() {
		case reflect.Float32, reflect.Float64:
			number := rv.Float()
			if !finiteNumber(number) {
				return nil, false
			}
			return number, true
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			return float64(rv.Int()), true
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return float64(rv.Uint()), true
		case reflect.Bool:
			return rv.Bool(), true
		case reflect.String:
			return rv.String(), true
		case reflect.Pointer, reflect.Interface:
			if rv.IsNil() {
				return nil, true
			}
			return visit(rv.Elem().Interface())
		case reflect.Slice, reflect.Array:
			if rv.Kind() == reflect.Slice {
				if rv.IsNil() {
					return []any{}, true
				}
				pointer := rv.Pointer()
				if active[pointer] && rv.Len() > 0 {
					return nil, false
				}
				active[pointer] = true
				defer delete(active, pointer)
			}
			out := make([]any, rv.Len())
			for index := range out {
				item, ok := visit(rv.Index(index).Interface())
				if !ok {
					return nil, false
				}
				out[index] = item
			}
			return out, true
		case reflect.Map:
			if rv.Type().Key().Kind() != reflect.String {
				return nil, false
			}
			if rv.IsNil() {
				return map[string]any{}, true
			}
			pointer := rv.Pointer()
			if active[pointer] {
				return nil, false
			}
			active[pointer] = true
			defer delete(active, pointer)
			out := make(map[string]any, rv.Len())
			iter := rv.MapRange()
			for iter.Next() {
				item, ok := visit(iter.Value().Interface())
				if !ok {
					return nil, false
				}
				out[iter.Key().String()] = item
			}
			return out, true
		}
		return nil, false
	}
	return visit(value)
}

func finiteNumber(number float64) bool {
	return !math.IsNaN(number) && !math.IsInf(number, 0) && !(number == 0 && math.Signbit(number))
}

func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// EncodePtcJsonWire flattens one validated JSON value for the process control
// channel. image encodes registered binding images.
func EncodePtcJsonWire(value ptcruntime.PtcJsonValue, image func(any) *PtcImageWire) (PtcJsonWire, error) {
	wire := PtcJsonWire{}
	pending := []any{value}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if current != nil && image != nil {
			if token := image(current); token != nil {
				wire = append(wire, *token)
				continue
			}
		}
		switch v := current.(type) {
		case nil, bool, float64, string:
			wire = append(wire, v)
		case []any:
			wire = append(wire, arrayWireToken{Kind: "array", Length: len(v)})
			for index := len(v) - 1; index >= 0; index-- {
				pending = append(pending, v[index])
			}
		case map[string]any:
			keys := sortedKeys(v)
			wire = append(wire, objectWireToken{Kind: "object", Keys: keys})
			for index := len(keys) - 1; index >= 0; index-- {
				pending = append(pending, v[keys[index]])
			}
		default:
			return nil, errors.New("cannot encode a non-JSON value")
		}
	}
	return wire, nil
}

// DecodePtcJsonWire rebuilds one lossless JSON value from the flat process
// wire (raw JSON). Malformed or incomplete traffic returns false.
func DecodePtcJsonWire(raw json.RawMessage, image func(PtcImageWire) any) (ptcruntime.PtcJsonValue, bool) {
	var tokens []json.RawMessage
	if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &tokens) != nil || len(tokens) == 0 {
		return nil, false
	}
	type frame struct {
		array  []any
		object map[string]any
		keys   []string
		length int
		index  int
	}
	var frames []*frame
	var root any
	rootAssigned := false
	attach := func(value any) bool {
		if len(frames) == 0 {
			if rootAssigned {
				return false
			}
			root, rootAssigned = value, true
			return true
		}
		parent := frames[len(frames)-1]
		if parent.index >= parent.length {
			return false
		}
		if parent.keys != nil {
			parent.object[parent.keys[parent.index]] = value
		} else {
			parent.array[parent.index] = value
		}
		parent.index++
		return true
	}
	for tokenIndex, token := range tokens {
		var value any
		var next *frame
		var decoded any
		if err := json.Unmarshal(token, &decoded); err != nil {
			return nil, false
		}
		switch v := decoded.(type) {
		case nil, bool, string:
			value = v
		case float64:
			if !finiteNumber(v) {
				return nil, false
			}
			value = v
		case map[string]any:
			remaining := len(tokens) - tokenIndex - 1
			switch v["kind"] {
			case "array":
				length, ok := v["length"].(float64)
				if len(v) != 2 || !ok || !isSafeInteger(length) || length < 0 || int(length) > remaining {
					return nil, false
				}
				array := make([]any, int(length))
				value = array
				if length > 0 {
					next = &frame{array: array, length: int(length)}
				}
			case "object":
				rawKeys, ok := v["keys"].([]any)
				if len(v) != 2 || !ok {
					return nil, false
				}
				keys := make([]string, 0, len(rawKeys))
				seen := map[string]bool{}
				for _, rawKey := range rawKeys {
					key, ok := rawKey.(string)
					if !ok || seen[key] {
						return nil, false
					}
					seen[key] = true
					keys = append(keys, key)
				}
				if len(keys) > remaining {
					return nil, false
				}
				object := make(map[string]any, len(keys))
				value = object
				if len(keys) > 0 {
					next = &frame{object: object, keys: keys, length: len(keys)}
				}
			case "image":
				wire, ok := parseImageToken(v)
				if !ok || image == nil {
					return nil, false
				}
				value = image(wire)
			default:
				return nil, false
			}
		default:
			return nil, false
		}
		if !attach(value) {
			return nil, false
		}
		if next != nil {
			frames = append(frames, next)
		}
		for len(frames) > 0 && frames[len(frames)-1].index >= frames[len(frames)-1].length {
			frames = frames[:len(frames)-1]
		}
	}
	if len(frames) != 0 {
		return nil, false
	}
	return root, true
}

func parseImageToken(token map[string]any) (PtcImageWire, bool) {
	if len(token) != 6 {
		return PtcImageWire{}, false
	}
	id, ok1 := token["id"].(string)
	attachmentID, ok2 := token["attachmentId"].(string)
	path, ok3 := token["path"].(string)
	width, ok4 := token["width"].(float64)
	height, ok5 := token["height"].(float64)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || id == "" || attachmentID == "" || path == "" ||
		!isSafeInteger(width) || width <= 0 || !isSafeInteger(height) || height <= 0 {
		return PtcImageWire{}, false
	}
	return PtcImageWire{Kind: "image", ID: id, AttachmentID: attachmentID, Path: path, Width: int(width), Height: int(height)}, true
}
