// Port of DSH packages/typert/protocol/src/json-value.ts: the lossless JSON
// checks every Remote carrier shares.

package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"reflect"
	"strconv"
)

// IsRemoteJSONValue reports whether a Go value crosses JSON transport without
// coercion or omission: nil, string, bool, finite numbers other than -0,
// []any and map[string]any of such values (no cycles), or a json.RawMessage
// holding such JSON.
func IsRemoteJSONValue(value any) bool {
	return visitJSONValue(value, map[uintptr]bool{})
}

// IsRemoteUplinkItem reports whether value may travel as one uplink item. Go
// has no top-level `undefined`, so this equals IsRemoteJSONValue; carriers
// represent an item without value as a nil json.RawMessage.
func IsRemoteUplinkItem(value any) bool {
	if raw, ok := value.(json.RawMessage); ok && raw == nil {
		return true
	}
	return IsRemoteJSONValue(value)
}

// IsRemoteJSONRaw reports whether raw is valid JSON whose numbers are all
// finite and not -0.
func IsRemoteJSONRaw(raw []byte) bool {
	if !json.Valid(raw) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return true
		}
		if err != nil {
			return false
		}
		if number, ok := token.(json.Number); ok && !finiteNonNegativeZero(string(number)) {
			return false
		}
	}
}

func finiteNonNegativeZero(text string) bool {
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
		return false
	}
	return !(value == 0 && math.Signbit(value))
}

func visitJSONValue(value any, ancestors map[uintptr]bool) bool {
	switch v := value.(type) {
	case nil, string, bool:
		return true
	case json.RawMessage:
		return v != nil && IsRemoteJSONRaw(v)
	case float64:
		return finiteFloat(v)
	case float32:
		return finiteFloat(float64(v))
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case json.Number:
		return finiteNonNegativeZero(string(v))
	case []any:
		key := reflect.ValueOf(v).Pointer()
		if len(v) > 0 && ancestors[key] {
			return false
		}
		ancestors[key] = true
		defer delete(ancestors, key)
		for _, item := range v {
			if !visitJSONValue(item, ancestors) {
				return false
			}
		}
		return true
	case map[string]any:
		if v == nil {
			return false
		}
		key := reflect.ValueOf(v).Pointer()
		if ancestors[key] {
			return false
		}
		ancestors[key] = true
		defer delete(ancestors, key)
		for _, item := range v {
			if !visitJSONValue(item, ancestors) {
				return false
			}
		}
		return true
	}
	// DSH checks a JavaScript array or record whatever its construction site;
	// a typed Go slice, array or string-keyed map is the same JSON value, so
	// accept it when every element is lossless too. A byte slice is excluded:
	// encoding/json turns it into a base64 string (a coercion DSH never makes).
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return false
		}
		if rv.Kind() == reflect.Slice && rv.Len() > 0 {
			key := rv.Pointer()
			if ancestors[key] {
				return false
			}
			ancestors[key] = true
			defer delete(ancestors, key)
		}
		for index := 0; index < rv.Len(); index++ {
			if !visitJSONValue(rv.Index(index).Interface(), ancestors) {
				return false
			}
		}
		return true
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String || rv.IsNil() {
			return false
		}
		key := rv.Pointer()
		if ancestors[key] {
			return false
		}
		ancestors[key] = true
		defer delete(ancestors, key)
		iter := rv.MapRange()
		for iter.Next() {
			if !visitJSONValue(iter.Value().Interface(), ancestors) {
				return false
			}
		}
		return true
	}
	return false
}

func finiteFloat(value float64) bool {
	return !math.IsInf(value, 0) && !math.IsNaN(value) && !(value == 0 && math.Signbit(value))
}
