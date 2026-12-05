// Go-only generator: turns DSH docs/persistence-schema.json (testdata copy)
// into schema_gen.go. TestSchemaGenFresh fails when the checked-in file is
// stale; run with ZK_UPDATE_SCHEMA=1 to rewrite it.

package v4events

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

type schemaProp struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Optional bool   `json:"optional"`
}

type schemaNode struct {
	Kind       string       `json:"kind"`
	Value      any          `json:"value"`
	Type       string       `json:"type"`
	Types      []string     `json:"types"`
	Element    string       `json:"element"`
	Properties []schemaProp `json:"properties"`
	Indices    []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"indices"`
	Elements []struct {
		Type string `json:"type"`
	} `json:"elements"`
	Reason string `json:"reason"`
}

type schemaFile struct {
	FormatVersion int `json:"formatVersion"`
	Roots         []struct {
		Key    string `json:"key"`
		Kind   string `json:"kind"`
		Event  string `json:"event"`
		Digest string `json:"digest"`
	} `json:"roots"`
	Types []struct {
		Digest  string   `json:"digest"`
		Names   []string `json:"names"`
		Sources []string `json:"sources"`
	} `json:"types"`
	Nodes map[string]schemaNode `json:"nodes"`
}

type generator struct {
	schema   schemaFile
	tsNames  map[string]string // node -> TS name
	tsSource map[string]string
	names    map[string]string // node -> Go name
	used     map[string]bool
	decls    map[string]string // Go name -> declaration
	order    []string
	// Report of nodes that were not modelled as Go sum types.
	raw       []string
	rawUnions map[string]string
}

func pascal(s string) string {
	var b strings.Builder
	up := true
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			up = true
			continue
		}
		if up {
			b.WriteRune(unicode.ToUpper(r))
			up = false
		} else {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" || unicode.IsDigit(rune(out[0])) {
		out = "V" + out
	}
	return out
}

func (g *generator) node(k string) schemaNode { return g.schema.Nodes[k] }

func (g *generator) unique(name string) string {
	candidate := name
	for i := 2; g.used[candidate]; i++ {
		candidate = fmt.Sprintf("%s%d", name, i)
	}
	g.used[candidate] = true
	return candidate
}

// nameFor returns (and reserves) the Go name of a named-type node.
func (g *generator) nameFor(k, context string) string {
	if n, ok := g.names[k]; ok {
		return n
	}
	base := context
	if ts, ok := g.tsNames[k]; ok {
		base = ts
	}
	n := g.unique(pascal(base))
	g.names[k] = n
	return n
}

func literalGo(v any) string {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return "nil"
}

func literalSF(v any) string {
	switch x := v.(type) {
	case float64:
		return "float64(" + literalGo(x) + ")"
	}
	return literalGo(v)
}

// discriminants returns the shared required literal property names of object variants.
func (g *generator) discriminants(objs []string) []string {
	var common map[string]bool
	for _, o := range objs {
		set := map[string]bool{}
		for _, p := range g.node(o).Properties {
			if !p.Optional && g.node(p.Type).Kind == "literal" {
				set[p.Name] = true
			}
		}
		if common == nil {
			common = set
			continue
		}
		for k := range common {
			if !set[k] {
				delete(common, k)
			}
		}
	}
	out := []string{}
	for k := range common {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// typeExpr returns the Go type expression for node k, generating declarations.
func (g *generator) typeExpr(k, context string) string {
	n := g.node(k)
	switch n.Kind {
	case "primitive":
		switch n.Type {
		case "number":
			return "float64"
		case "string":
			return "string"
		case "boolean":
			return "bool"
		}
		return "JSONValue"
	case "literal":
		switch n.Value.(type) {
		case string:
			return "string"
		case float64:
			return "float64"
		case bool:
			return "bool"
		}
		return "JSONValue"
	case "opaque":
		return "JSONValue"
	case "array":
		return "[]" + g.typeExpr(n.Element, context+"Item")
	case "tuple":
		if len(n.Elements) == 1 {
			return "[]" + g.typeExpr(n.Elements[0].Type, context+"Item")
		}
		return "[]JSONValue"
	case "object":
		if len(n.Properties) == 0 && len(n.Indices) > 0 {
			return "map[string]" + g.typeExpr(n.Indices[0].Value, context+"Value")
		}
		if len(n.Indices) > 0 {
			g.raw = append(g.raw, k+" object with properties and index signature")
			return "JSONValue"
		}
		return g.structType(k, context)
	case "union":
		return g.unionType(k, context)
	}
	return "JSONValue"
}

func (g *generator) structType(k, context string) string {
	name := g.nameFor(k, context)
	if _, started := g.decls[name]; started {
		return name
	}
	g.decls[name] = "" // reserve, prevents recursion loops
	n := g.node(k)
	var b strings.Builder
	if _, ok := g.tsNames[k]; ok {
		fmt.Fprintf(&b, "// %s mirrors DSH %s (schema node %s).\n", name, g.tsSource[k], k)
	} else {
		fmt.Fprintf(&b, "// %s is an anonymous DSH object type (schema node %s).\n", name, k)
	}
	fmt.Fprintf(&b, "type %s struct {\n", name)
	usedFields := map[string]bool{}
	for _, p := range n.Properties {
		field := pascal(p.Name)
		for i := 2; usedFields[field]; i++ {
			field = fmt.Sprintf("%s%d", pascal(p.Name), i)
		}
		usedFields[field] = true
		typ := g.typeExpr(p.Type, name+pascal(p.Name))
		tag := p.Name
		if p.Optional {
			if !strings.HasPrefix(typ, "[]") && !strings.HasPrefix(typ, "map[") && typ != "JSONValue" && !g.isWrapper(typ) {
				typ = "*" + typ
			}
			tag += ",omitzero"
		}
		comment := ""
		if lit := g.node(p.Type); lit.Kind == "literal" {
			comment = " // always " + literalGo(lit.Value)
		}
		fmt.Fprintf(&b, "\t%s %s `json:%q`%s\n", field, typ, tag, comment)
	}
	b.WriteString("}\n")
	g.decls[name] = b.String()
	g.order = append(g.order, name)
	return name
}

var wrappers = map[string]bool{}

func (g *generator) isWrapper(typ string) bool { return wrappers[typ] }

func (g *generator) unionType(k, context string) string {
	if name, ok := g.names[k]; ok {
		if _, started := g.decls[name]; started {
			return name
		}
	}
	if typ, ok := g.rawUnions[k]; ok {
		return typ
	}
	n := g.node(k)
	var lits, objs, others []string
	for _, t := range n.Types {
		switch g.node(t).Kind {
		case "literal":
			lits = append(lits, t)
		case "object":
			objs = append(objs, t)
		default:
			others = append(others, t)
		}
	}
	// Pure string-literal union: a named string type with constants.
	if len(objs) == 0 && len(others) == 0 {
		allStrings, allBools, allNumbers := true, true, true
		for _, l := range lits {
			switch g.node(l).Value.(type) {
			case string:
				allBools, allNumbers = false, false
			case bool:
				allStrings, allNumbers = false, false
			case float64:
				allStrings, allBools = false, false
			}
		}
		switch {
		case allBools:
			return "bool"
		case allNumbers:
			return "float64"
		case allStrings:
			name := g.nameFor(k, context)
			var b strings.Builder
			fmt.Fprintf(&b, "// %s is a closed string vocabulary (schema node %s).\ntype %s string\n\n", name, k, name)
			b.WriteString("const (\n")
			for _, l := range lits {
				v := g.node(l).Value.(string)
				fmt.Fprintf(&b, "\t%s %s = %q\n", g.unique(name+pascal(v)), name, v)
			}
			b.WriteString(")\n")
			g.decls[name] = b.String()
			g.order = append(g.order, name)
			return name
		}
	}
	disc := []string{}
	if len(objs) > 0 {
		disc = g.discriminants(objs)
	}
	if len(others) == 0 && len(lits) == 0 && len(objs) > 1 && len(disc) == 0 {
		if merged, ok := g.mergedStruct(k, objs, context); ok {
			g.raw = append(g.raw, fmt.Sprintf("%s union %s (%d object members, no discriminant): merged into one struct %s; cross-member constraints are not enforced", k, g.label(k, context), len(objs), merged))
			g.rawUnions[k] = merged
			return merged
		}
	}
	if len(others) > 0 || len(objs) == 0 || len(disc) == 0 {
		g.raw = append(g.raw, fmt.Sprintf("%s union %s (%d members) has no literal discriminant: modelled as JSONValue", k, g.label(k, context), len(n.Types)))
		g.rawUnions[k] = "JSONValue"
		return "JSONValue"
	}
	name := g.nameFor(k, context)
	wrappers[name] = true
	g.decls[name] = ""
	var variants []string
	var b strings.Builder
	for _, o := range objs {
		var parts []string
		for _, p := range g.node(o).Properties {
			for _, d := range disc {
				if p.Name == d {
					parts = append(parts, fmt.Sprint(g.node(p.Type).Value))
				}
			}
		}
		vname := g.structType(o, name+pascal(strings.Join(parts, " ")))
		var dm, lm, keys, req []string
		for _, p := range g.node(o).Properties {
			keys = append(keys, fmt.Sprintf("%q", p.Name))
			if p.Optional {
				continue
			}
			req = append(req, fmt.Sprintf("%q", p.Name))
			if g.node(p.Type).Kind == "literal" {
				lm = append(lm, fmt.Sprintf("%q: %s", p.Name, literalSF(g.node(p.Type).Value)))
			}
			for _, d := range disc {
				if p.Name == d {
					dm = append(dm, fmt.Sprintf("%q: %s", d, literalSF(g.node(p.Type).Value)))
				}
			}
		}
		variants = append(variants, fmt.Sprintf("\t{discriminant: map[string]sf.Value{%s}, literals: map[string]sf.Value{%s}, keys: []string{%s}, required: []string{%s}, make: func() any { return new(%s) }},\n",
			strings.Join(dm, ", "), strings.Join(lm, ", "), strings.Join(keys, ", "), strings.Join(req, ", "), vname))
	}
	var litVals []string
	for _, l := range lits {
		litVals = append(litVals, literalSF(g.node(l).Value))
	}
	fmt.Fprintf(&b, "// %s is a discriminated union on %s (schema node %s). V holds a\n", name, strings.Join(disc, "+"), k)
	b.WriteString("// pointer to one variant struct")
	if len(lits) > 0 {
		b.WriteString(", a literal member value")
	}
	b.WriteString(", or a JSONValue for an unknown variant.\n")
	fmt.Fprintf(&b, "type %s struct{ V any }\n\n", name)
	fmt.Fprintf(&b, "// IsZero reports whether the union is absent (for omitzero).\nfunc (u %s) IsZero() bool { return u.V == nil }\n\n", name)
	fmt.Fprintf(&b, "// MarshalJSON encodes the held variant.\nfunc (u %s) MarshalJSON() ([]byte, error) { return marshalUnion(u.V) }\n\n", name)
	lower := strings.ToLower(name[:1]) + name[1:]
	fmt.Fprintf(&b, "// UnmarshalJSON decodes the variant selected by its discriminant.\nfunc (u *%s) UnmarshalJSON(b []byte) error {\n\treturn unmarshalUnion(b, &u.V, %sVariants, %sLiterals)\n}\n\n", name, lower, lower)
	fmt.Fprintf(&b, "var %sVariants = []unionVariant{\n%s}\n\n", lower, strings.Join(variants, ""))
	fmt.Fprintf(&b, "var %sLiterals = []sf.Value{%s}\n", lower, strings.Join(litVals, ", "))
	g.decls[name] = b.String()
	g.order = append(g.order, name)
	return name
}

// mergedStruct merges object variants whose shared members have identical types.
func (g *generator) mergedStruct(k string, objs []string, context string) (string, bool) {
	types := map[string]string{}
	count := map[string]int{}
	optional := map[string]bool{}
	var names []string
	for _, o := range objs {
		for _, p := range g.node(o).Properties {
			if t, ok := types[p.Name]; ok && t != p.Type {
				return "", false
			}
			if _, ok := types[p.Name]; !ok {
				names = append(names, p.Name)
			}
			types[p.Name] = p.Type
			count[p.Name]++
			if p.Optional {
				optional[p.Name] = true
			}
		}
	}
	sort.Strings(names)
	merged := schemaNode{Kind: "object"}
	for _, name := range names {
		merged.Properties = append(merged.Properties, schemaProp{Name: name, Type: types[name], Optional: optional[name] || count[name] < len(objs)})
	}
	g.schema.Nodes[k+"#merged"] = merged
	if ts, ok := g.tsNames[k]; ok {
		g.tsNames[k+"#merged"] = ts
		g.tsSource[k+"#merged"] = g.tsSource[k]
	}
	return g.structType(k+"#merged", context), true
}

func (g *generator) label(k, context string) string {
	if ts, ok := g.tsNames[k]; ok {
		return ts
	}
	return context
}

func generateSchema(data []byte) ([]byte, []string, error) {
	g := &generator{tsNames: map[string]string{}, tsSource: map[string]string{}, names: map[string]string{}, used: map[string]bool{}, decls: map[string]string{}, rawUnions: map[string]string{}}
	wrappers = map[string]bool{}
	if err := json.Unmarshal(data, &g.schema); err != nil {
		return nil, nil, err
	}
	for _, t := range g.schema.Types {
		if len(t.Names) == 0 {
			continue
		}
		k := t.Digest[:16]
		if g.node(k).Kind == "primitive" {
			continue
		}
		g.tsNames[k] = strings.SplitN(t.Names[0], "#", 2)[1]
		g.tsSource[k] = t.Names[0]
	}
	var events []string
	eventTypes := map[string]string{}
	for _, r := range g.schema.Roots {
		k := r.Digest[:16]
		switch r.Kind {
		case "header":
			g.typeExpr(k, r.Key)
		case "envelope":
			g.typeExpr(k, r.Key)
		case "event":
			// Name the data payload first so it gets the event-derived name.
			for _, p := range g.node(k).Properties {
				if p.Name == "data" {
					g.typeExpr(p.Type, pascal(r.Event)+"Data")
				}
			}
			if _, named := g.tsNames[k]; !named {
				g.names[k] = g.unique(pascal(r.Event) + "Event")
			}
			name := g.typeExpr(k, pascal(r.Event)+"Event")
			events = append(events, r.Event)
			eventTypes[r.Event] = name
		}
	}
	var b bytes.Buffer
	b.WriteString("// Code generated by gen_test.go from DSH docs/persistence-schema.json; DO NOT EDIT.\n\n")
	b.WriteString("package v4events\n\nimport sf \"github.com/zeokeel/zeokeel/packages/session/session-format\"\n\n")
	b.WriteString("// SchemaEventTypes lists every v4 event type of the persistence schema, in schema order.\n")
	b.WriteString("var SchemaEventTypes = []string{\n")
	for _, e := range events {
		fmt.Fprintf(&b, "\t%q,\n", e)
	}
	b.WriteString("}\n\n// NewEvent returns a fresh typed envelope for a known v4 event type.\nfunc NewEvent(eventType string) (any, bool) {\n\tswitch eventType {\n")
	for _, e := range events {
		fmt.Fprintf(&b, "\tcase %q:\n\t\treturn new(%s), true\n", e, eventTypes[e])
	}
	b.WriteString("\t}\n\treturn nil, false\n}\n\n")
	for _, name := range g.order {
		b.WriteString(g.decls[name])
		b.WriteString("\n")
	}
	out, err := format.Source(b.Bytes())
	if err != nil {
		return b.Bytes(), g.raw, err
	}
	return out, g.raw, nil
}

func TestSchemaGenFresh(t *testing.T) {
	data, err := os.ReadFile("testdata/persistence-schema.json")
	if err != nil {
		t.Fatal(err)
	}
	out, raw, err := generateSchema(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range raw {
		t.Log("not modelled as a Go sum type:", r)
	}
	if os.Getenv("ZK_UPDATE_SCHEMA") == "1" {
		if err := os.WriteFile("schema_gen.go", out, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	current, err := os.ReadFile("schema_gen.go")
	if err != nil || !bytes.Equal(current, out) {
		t.Fatal("schema_gen.go is stale; rerun with ZK_UPDATE_SCHEMA=1")
	}
}
