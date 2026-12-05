// Golden comparison with the published @deepseek-ai/schemastery build:
// testdata/golden.json holds, per schema, its toJSON() (uids compared by
// rank), toString() and the outcome of validating each input. The fixture is
// regenerated from the npm artifact with node (see testdata/README).

package schemastery

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strconv"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

var goldenSchemas = map[string]func() *Schema{
	"string":        func() *Schema { return String() },
	"stringDefault": func() *Schema { return String().Default("a").Description("desc") },
	"required":      func() *Schema { return String().Required() },
	"number":        func() *Schema { return Number().Min(1).Max(10) },
	"natural":       func() *Schema { return Natural() },
	"percent":       func() *Schema { return Percent() },
	"step":          func() *Schema { return Number().Step(0.1) },
	"boolean":       func() *Schema { return Boolean().Default(true) },
	"const":         func() *Schema { return Const("x") },
	"constNum":      func() *Schema { return Const(3) },
	"pattern":       func() *Schema { return String().Pattern("^a+$", "i") },
	"array":         func() *Schema { return Array(Number()).Min(1) },
	"arrayCtor":     func() *Schema { return Array(StringType) },
	"dict":          func() *Schema { return Dict(Boolean()) },
	"tuple":         func() *Schema { return Tuple(String(), Number()) },
	"object": func() *Schema {
		return Object(
			Field("host", String().Default("127.0.0.1").Description("bind address")),
			Field("port", Natural().Max(65535).Default(3080)),
			Field("secret", String().Role("secret").Hidden()),
			Field("nested", Object(Field("a", Boolean().Required()), Field("b", Array(String()))).Collapse()),
		)
	},
	"union": func() *Schema { return Union("a", "b", Number()) },
	"intersect": func() *Schema {
		return Intersect(Object(Field("a", String())), Object(Field("b", Number().Default(1))))
	},
	"transformPreserve": func() *Schema { return Date() },
	"regExp":            func() *Schema { return RegExp("i") },
	"bitset":            func() *Schema { return Bitset(Bit{"a", 1}, Bit{"b", 2}, Bit{"c", 4}) },
	"any":               func() *Schema { return Any() },
	"never":             func() *Schema { return Never() },
	"volatile": func() *Schema {
		return Object(Field("key", String().Role("secret").Volatile()), Field("model", String().Default("m").Volatile()))
	},
	"badges": func() *Schema { return String().Deprecated().Experimental().Link("https://x").Comment("c").Disabled() },
	"loose":  func() *Schema { return Number().Max(3).Default(2).Loose() },
	"i18n": func() *Schema {
		return Object(Field("a", String().Description("A")), Field("b", Array(String()))).I18n(map[string]any{
			"zh": map[string]any{"$description": "根", "a": "甲", "b": map[string]any{"$description": "乙"}},
			"en": map[string]any{"a": "A!"},
		})
	},
	"dictKey": func() *Schema { return Dict(Number(), Union("x", "y")) },
	"lazy": func() *Schema {
		var node *Schema
		node = Object(Field("name", String()), Field("children", Array(Lazy(func() *Schema { return node }))))
		return node
	},
}

type goldenCase struct {
	Input  any    `json:"input"`
	Output any    `json:"output"`
	Error  string `json:"error"`
}

type goldenEntry struct {
	JSON   map[string]any `json:"json"`
	String any            `json:"string"`
	Cases  []goldenCase   `json:"cases"`
}

// normalizeRefs renumbers uids by rank so independent uid counters compare.
func normalizeRefs(t *testing.T, raw []byte) any {
	t.Helper()
	var doc struct {
		UID  int64                      `json:"uid"`
		Refs map[string]json.RawMessage `json:"refs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("toJSON: %v: %s", err, raw)
	}
	uids := make([]int64, 0, len(doc.Refs))
	for key := range doc.Refs {
		uid, _ := strconv.ParseInt(key, 10, 64)
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	rank := map[float64]float64{}
	for i, uid := range uids {
		rank[float64(uid)] = float64(i)
	}
	refs := make([]any, len(uids))
	for i, uid := range uids {
		var node map[string]any
		_ = json.Unmarshal(doc.Refs[strconv.FormatInt(uid, 10)], &node)
		for _, key := range []string{"inner", "sKey"} {
			if v, ok := node[key].(float64); ok {
				node[key] = rank[v]
			}
		}
		if list, ok := node["list"].([]any); ok {
			for j, v := range list {
				list[j] = rank[v.(float64)]
			}
		}
		if dict, ok := node["dict"].(map[string]any); ok {
			for k, v := range dict {
				dict[k] = rank[v.(float64)]
			}
		}
		refs[i] = node
	}
	return map[string]any{"root": rank[float64(doc.UID)], "refs": refs}
}

func plainOutput(v any) any {
	switch x := v.(type) {
	case *cosmokit.Volatile:
		return map[string]any{"$volatile": plainOutput(x.Get())}
	case map[string]any:
		out := map[string]any{}
		for k, item := range x {
			out[k] = plainOutput(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = plainOutput(item)
		}
		return out
	}
	return v
}

func canonical(v any) any {
	encoded, _ := json.Marshal(jsonSafe(v))
	var out any
	_ = json.Unmarshal(encoded, &out)
	return out
}

func TestGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]goldenEntry
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	for name, entry := range golden {
		build, ok := goldenSchemas[name]
		if !ok {
			t.Errorf("%s: no Go schema", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			schema := build()
			want, _ := json.Marshal(entry.JSON)
			if got, exp := normalizeRefs(t, schema.ToJSON()), normalizeRefs(t, want); !reflect.DeepEqual(got, exp) {
				gotJSON, _ := json.Marshal(got)
				expJSON, _ := json.Marshal(exp)
				t.Errorf("toJSON\n got %s\nwant %s", gotJSON, expJSON)
			}
			if got := schema.String(); got != jsString(entry.String) {
				t.Errorf("toString: got %q, want %q", got, entry.String)
			}
			for _, c := range entry.Cases {
				input := c.Input
				if input == "$undefined" {
					input = nil
				}
				out, err := schema.Parse(input)
				if c.Error != "" {
					if err == nil || err.Error() != c.Error {
						t.Errorf("input %v: got (%v, %v), want error %q", c.Input, out, err, c.Error)
					}
					continue
				}
				if err != nil {
					t.Errorf("input %v: unexpected error %v", c.Input, err)
					continue
				}
				want := c.Output
				if want == "$undefined" {
					want = nil
				}
				if got := canonical(plainOutput(out)); !reflect.DeepEqual(got, canonical(want)) {
					t.Errorf("input %v: got %#v, want %#v", c.Input, got, want)
				}
			}
		})
	}
}
