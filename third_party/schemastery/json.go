// Schema.prototype.toJSON of DSH vendor/schemastery: the wire form
// `{ "uid": <root uid>, "refs": { "<uid>": <node>, … } }`. Each node lists its
// own enumerable properties in JavaScript property order (type, meta, then
// the constructor's fields), nested schemas become uids, refs are keyed in
// ascending numeric order, functions and undefined values are dropped.

package schemastery

import (
	"bytes"
	"encoding/json"
	"sort"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

type serializer struct {
	refs map[int64][]byte
}

func (ser *serializer) ref(s *Schema) int64 {
	if _, ok := ser.refs[s.uid]; ok {
		return s.uid
	}
	ser.refs[s.uid] = nil
	var buf bytes.Buffer
	ser.node(&buf, s)
	ser.refs[s.uid] = buf.Bytes()
	return s.uid
}

func (ser *serializer) node(buf *bytes.Buffer, s *Schema) {
	buf.WriteString(`{"type":`)
	writeJSONString(buf, s.Type)
	writeUID := func(key string, child *Schema) {
		if child == nil {
			return
		}
		buf.WriteString(`,"` + key + `":`)
		buf.WriteString(cosmokit.NumberToString(float64(ser.ref(child))))
	}
	for _, field := range s.fields {
		switch field {
		case "meta":
			buf.WriteString(`,"meta":{`)
			first := true
			for _, key := range s.meta.keys {
				item := s.meta.values[key]
				if item == undefined || isFunc(item) {
					continue
				}
				if !first {
					buf.WriteByte(',')
				}
				first = false
				writeJSONString(buf, key)
				buf.WriteByte(':')
				writeJSONWith(buf, item, ser)
			}
			buf.WriteByte('}')
		case "inner":
			inner := s.Inner
			if inner == nil && s.Type == "lazy" {
				inner, _ = s.lazyInner(nil, false)
			}
			writeUID("inner", inner)
		case "sKey":
			writeUID("sKey", s.SKey)
		case "list":
			if s.List == nil {
				continue
			}
			buf.WriteString(`,"list":[`)
			for i, item := range s.List {
				if i > 0 {
					buf.WriteByte(',')
				}
				buf.WriteString(cosmokit.NumberToString(float64(ser.ref(item))))
			}
			buf.WriteByte(']')
		case "dict":
			if s.Dict == nil {
				continue
			}
			buf.WriteString(`,"dict":{`)
			for i, key := range s.DictKeys {
				if i > 0 {
					buf.WriteByte(',')
				}
				writeJSONString(buf, key)
				buf.WriteByte(':')
				buf.WriteString(cosmokit.NumberToString(float64(ser.ref(s.Dict[key]))))
			}
			buf.WriteByte('}')
		case "bits":
			buf.WriteString(`,"bits":{`)
			for i, bit := range s.Bits {
				if i > 0 {
					buf.WriteByte(',')
				}
				writeJSONString(buf, bit.Key)
				buf.WriteByte(':')
				buf.WriteString(cosmokit.NumberToString(float64(bit.Value)))
			}
			buf.WriteByte('}')
		case "value":
			if s.Value == undefined || isFunc(s.Value) {
				continue
			}
			buf.WriteString(`,"value":`)
			writeJSONWith(buf, s.Value, ser)
		case "callback":
			if s.CallbackSource == "" {
				continue
			}
			buf.WriteString(`,"callback":`)
			writeJSONString(buf, s.CallbackSource)
		case "preserve":
			if !s.HasPreserve {
				continue
			}
			buf.WriteString(`,"preserve":`)
			writeJSONWith(buf, s.Preserve, ser)
		case "constructor":
			buf.WriteString(`,"constructor":`)
			writeJSONString(buf, s.Constructor)
		}
	}
	buf.WriteByte('}')
}

func (s *Schema) writeJSON(buf *bytes.Buffer) {
	ser := &serializer{refs: map[int64][]byte{}}
	root := ser.ref(s)
	uids := make([]int64, 0, len(ser.refs))
	for uid := range ser.refs {
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	buf.WriteString(`{"uid":`)
	buf.WriteString(cosmokit.NumberToString(float64(root)))
	buf.WriteString(`,"refs":{`)
	for i, uid := range uids {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(`"` + cosmokit.NumberToString(float64(uid)) + `":`)
		buf.Write(ser.refs[uid])
	}
	buf.WriteString("}}")
}

// ToJSON serialises the schema with shared and recursive references
// preserved (`schema.toJSON()` stringified).
func (s *Schema) ToJSON() json.RawMessage {
	var buf bytes.Buffer
	s.writeJSON(&buf)
	return buf.Bytes()
}

// MarshalJSON implements json.Marshaler with ToJSON.
func (s *Schema) MarshalJSON() ([]byte, error) { return s.ToJSON(), nil }
