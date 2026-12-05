// Go-only counterpart of `new Schema(schema.toJSON())` in DSH: a detached
// copy of a schema graph whose nodes and meta objects can be edited without
// touching the source.

package schemastery

// Clone deep-copies the schema graph: every node gets a fresh uid and its own
// meta, shared and recursive references stay shared within the copy, and
// meta values are kept by reference (DSH round-trips them through JSON).
// Transform callbacks and Is tests are carried over, which the JSON round trip
// in DSH would drop.
func (s *Schema) Clone() *Schema {
	return cloneNode(s, map[*Schema]*Schema{})
}

func cloneNode(s *Schema, seen map[*Schema]*Schema) *Schema {
	if s == nil {
		return nil
	}
	if out, ok := seen[s]; ok {
		return out
	}
	out := s.copy()
	seen[s] = out
	out.meta = s.meta.clone()
	out.Inner = cloneNode(s.Inner, seen)
	out.SKey = cloneNode(s.SKey, seen)
	if s.List != nil {
		out.List = make([]*Schema, len(s.List))
		for i, item := range s.List {
			out.List[i] = cloneNode(item, seen)
		}
	}
	if s.Dict != nil {
		out.Dict = make(map[string]*Schema, len(s.Dict))
		for _, key := range s.DictKeys {
			out.Dict[key] = cloneNode(s.Dict[key], seen)
		}
		out.DictKeys = append([]string(nil), s.DictKeys...)
	}
	if s.Bits != nil {
		out.Bits = append([]Bit(nil), s.Bits...)
	}
	return out
}
