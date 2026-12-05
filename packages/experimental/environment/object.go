// Go spelling of the JavaScript object that crosses the execution environment
// wire (DSH src/types.ts `EnvironmentValue`'s object case).
//
// DSH ships plain JavaScript objects through `node:v8`, so a member's value may
// be `undefined` and a member's order follows JavaScript's own-property order
// (canonical array indices ascending first, then insertion order). The shared
// lossless-JSON object (`sessionformat.Object`, PORTING §D29) deliberately
// cannot hold `undefined` — there the member vanishes from JSON — so this file
// keeps the ordered keys while allowing `undefined` member values. Everything
// this package sends as JSON still goes through sessionformat; only the binary
// clone uses Object.

package environment

import (
	"encoding/json"
	"fmt"
	"math"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Object is a structured-clone object with JavaScript own-property order.
type Object struct {
	keys []string
	vals map[string]Value
}

// NewObject builds an object from alternating key/value arguments, in the
// order given. A key that exists already keeps its position.
func NewObject(kv ...any) *Object {
	if len(kv)%2 != 0 {
		panic("environment.NewObject: odd argument count")
	}
	object := &Object{vals: make(map[string]Value, len(kv)/2)}
	for index := 0; index < len(kv); index += 2 {
		key, ok := kv[index].(string)
		if !ok {
			panic(fmt.Sprintf("environment.NewObject: key %v is not a string", kv[index]))
		}
		object.Set(key, kv[index+1])
	}
	return object
}

// Len returns the number of own members.
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Keys returns the member names in JavaScript own-property order.
func (o *Object) Keys() []string {
	if o == nil {
		return nil
	}
	out := make([]string, len(o.keys))
	copy(out, o.keys)
	return out
}

// Has reports whether the object has the member.
func (o *Object) Has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.vals[key]
	return ok
}

// Get returns the member value and whether it exists.
func (o *Object) Get(key string) (Value, bool) {
	if o == nil {
		return nil, false
	}
	value, ok := o.vals[key]
	return value, ok
}

// At returns the member value, or `undefined` (`sf.Undefined`) when absent.
func (o *Object) At(key string) Value {
	value, ok := o.Get(key)
	if !ok {
		return sf.Undefined
	}
	return value
}

// Set assigns a member in place. A new key takes its JavaScript position; an
// existing key keeps its position. `undefined` stays a member value.
func (o *Object) Set(key string, value Value) {
	if o.vals == nil {
		o.vals = map[string]Value{}
	}
	value = normalizeNumber(value)
	if _, ok := o.vals[key]; ok {
		o.vals[key] = value
		return
	}
	o.vals[key] = value
	if index, ok := arrayIndexKey(key); ok {
		position := 0
		for position < len(o.keys) {
			other, isIndex := arrayIndexKey(o.keys[position])
			if !isIndex || other > index {
				break
			}
			position++
		}
		o.keys = append(o.keys, "")
		copy(o.keys[position+1:], o.keys[position:])
		o.keys[position] = key
		return
	}
	o.keys = append(o.keys, key)
}

// Range calls fn for every member in own-property order until fn reports false.
func (o *Object) Range(fn func(key string, value Value) bool) {
	if o == nil {
		return
	}
	for _, key := range o.keys {
		if !fn(key, o.vals[key]) {
			return
		}
	}
}

// MarshalJSON encodes the members that JSON would keep, in own-property order.
func (o *Object) MarshalJSON() ([]byte, error) {
	snapshot := sf.NewObject()
	o.Range(func(key string, value Value) bool {
		if !sf.IsUndefined(value) {
			snapshot.Set(key, value)
		}
		return true
	})
	return json.Marshal(snapshot)
}

// AsObject returns v as a clone object.
func AsObject(v Value) (*Object, bool) {
	object, ok := v.(*Object)
	return object, ok && object != nil
}

// normalizeNumber converts Go integer kinds to float64, as JavaScript numbers
// are doubles.
func normalizeNumber(v Value) Value {
	switch value := v.(type) {
	case int:
		return float64(value)
	case int8:
		return float64(value)
	case int16:
		return float64(value)
	case int32:
		return float64(value)
	case int64:
		return float64(value)
	case uint:
		return float64(value)
	case uint8:
		return float64(value)
	case uint16:
		return float64(value)
	case uint32:
		return float64(value)
	case uint64:
		return float64(value)
	case float32:
		return float64(value)
	case float64:
		if math.IsNaN(value) {
			return value
		}
		return value
	default:
		return v
	}
}
