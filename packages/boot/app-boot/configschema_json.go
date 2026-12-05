// JSON annotation handling for the config-schema projector (DSH
// config-schema/projector.ts `jsonValue` and `constant`): copy JSON-compatible
// annotations without silently converting non-JSON values, and compare values
// the way Ajv does.
//
// Go deviation (PARITY.md): JavaScript objects keep their insertion order;
// Go maps do not, so a map-typed annotation prints its keys sorted.

package appboot

import (
	"fmt"
	"math"
	"reflect"
	"sort"

	"github.com/zeokeel/zeokeel/packages/session/session-format"
)

// toJSONValue copies a value into the ordered JSON model, refusing anything
// JSON cannot represent (`jsonValue`).
func toJSONValue(value any) (sessionformat.Value, error) {
	return convertJSONValue(reflect.ValueOf(value), 0)
}

func convertJSONValue(value reflect.Value, depth int) (sessionformat.Value, error) {
	const maxAnnotationDepth = 512
	if depth > maxAnnotationDepth {
		return nil, fmt.Errorf("schema annotation is nested too deeply")
	}
	if !value.IsValid() {
		return nil, nil
	}
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		if value.IsNil() {
			return nil, nil
		}
		return convertJSONValue(value.Elem(), depth+1)
	case reflect.Bool:
		return value.Bool(), nil
	case reflect.String:
		return value.String(), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(value.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return float64(value.Uint()), nil
	case reflect.Float32, reflect.Float64:
		number := value.Float()
		if math.IsInf(number, 0) || math.IsNaN(number) {
			return nil, fmt.Errorf("schema annotation is not JSON-compatible")
		}
		return number, nil
	case reflect.Slice, reflect.Array:
		if value.Kind() == reflect.Slice && value.IsNil() {
			return nil, nil
		}
		out := make([]sessionformat.Value, value.Len())
		for index := range out {
			item, err := convertJSONValue(value.Index(index), depth+1)
			if err != nil {
				return nil, err
			}
			out[index] = item
		}
		return out, nil
	case reflect.Map:
		if value.Type().Key().Kind() != reflect.String {
			return nil, fmt.Errorf("schema annotation contains a non-JSON object")
		}
		if value.IsNil() {
			return nil, nil
		}
		keys := value.MapKeys()
		names := make([]string, len(keys))
		for index, key := range keys {
			names[index] = key.String()
		}
		sort.Strings(names)
		out := sessionformat.NewObject()
		for _, name := range names {
			item, err := convertJSONValue(value.MapIndex(reflect.ValueOf(name).Convert(value.Type().Key())), depth+1)
			if err != nil {
				return nil, err
			}
			out.Set(name, item)
		}
		return out, nil
	case reflect.Struct:
		if object, ok := value.Interface().(sessionformat.Object); ok {
			_ = object
		}
		out := sessionformat.NewObject()
		kind := value.Type()
		for index := 0; index < kind.NumField(); index++ {
			field := kind.Field(index)
			if !field.IsExported() {
				continue
			}
			name, tagged := field.Tag.Lookup("json")
			if tagged {
				name = jsonTagName(name)
				if name == "-" {
					continue
				}
			}
			if name == "" {
				name = field.Name
			}
			item, err := convertJSONValue(value.Field(index), depth+1)
			if err != nil {
				return nil, err
			}
			if item == nil && tagged && hasOmitEmpty(field.Tag.Get("json")) {
				continue
			}
			out.Set(name, item)
		}
		return out, nil
	}
	return nil, fmt.Errorf("schema annotation is not JSON-compatible")
}

func jsonTagName(tag string) string {
	for index := 0; index < len(tag); index++ {
		if tag[index] == ',' {
			return tag[:index]
		}
	}
	return tag
}

func hasOmitEmpty(tag string) bool {
	for index := 0; index < len(tag); index++ {
		if tag[index] != ',' {
			continue
		}
		option := tag[index+1:]
		for len(option) > 0 {
			end := len(option)
			for i := 0; i < len(option); i++ {
				if option[i] == ',' {
					end = i
					break
				}
			}
			if option[:end] == "omitempty" {
				return true
			}
			if end == len(option) {
				break
			}
			option = option[end+1:]
		}
	}
	return false
}

// deepEqualJSON is Ajv's strict equality for `const` and `enum` values: numbers
// compare by value, objects member by member.
func deepEqualJSON(left, right sessionformat.Value) bool {
	switch l := left.(type) {
	case nil:
		return right == nil
	case bool:
		r, ok := right.(bool)
		return ok && l == r
	case float64:
		r, ok := right.(float64)
		return ok && l == r
	case string:
		r, ok := right.(string)
		return ok && l == r
	case []sessionformat.Value:
		r, ok := right.([]sessionformat.Value)
		if !ok || len(l) != len(r) {
			return false
		}
		for index := range l {
			if !deepEqualJSON(l[index], r[index]) {
				return false
			}
		}
		return true
	case *sessionformat.Object:
		r, ok := right.(*sessionformat.Object)
		if !ok || l.Len() != r.Len() {
			return false
		}
		for _, key := range l.Keys() {
			rv, present := r.Get(key)
			if !present {
				return false
			}
			lv, _ := l.Get(key)
			if !deepEqualJSON(lv, rv) {
				return false
			}
		}
		return true
	}
	return false
}
