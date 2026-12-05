// Wire shape model shared by both sides of the audit.
//
// A shape is the object graph a value exposes on the wire: object fields in
// declaration order, array items, primitives, unions, and the two "cannot be
// compared" kinds ("opaque" for untyped JSON, "unknown" for whatever the
// static scan failed to resolve). Opaque and unknown shapes never produce a
// difference; they are reported as unanalyzable instead.
package main

import (
	"fmt"
	"strings"
)

type shapeKind string

const (
	shapeVoid      shapeKind = "void"
	shapeObject    shapeKind = "object"
	shapeArray     shapeKind = "array"
	shapePrimitive shapeKind = "primitive"
	shapeUnion     shapeKind = "union"
	shapeOpaque    shapeKind = "opaque"
	shapeUnknown   shapeKind = "unknown"
)

// shapeField is one object member: the wire name, whether it may be absent,
// and its value shape.
type shapeField struct {
	Name     string
	Optional bool
	Shape    *shape
}

type shape struct {
	Kind shapeKind
	// Prim is the primitive type name ("string", "number", "boolean", "null").
	Prim string
	// Fields are the object members in declaration order.
	Fields []shapeField
	// Item is the element shape of an array.
	Item *shape
	// Union holds the alternatives of a union; Unions counts every alternative
	// even when they were not expanded.
	Union  []*shape
	Unions int
	// Open is set when the DSH schema allows additional properties, which makes
	// extra Go fields harmless on the wire.
	Open bool
	// Note explains an unknown or union shape.
	Note string
}

func (s *shape) isComparable() bool {
	return s != nil && s.Kind != shapeUnion && s.Kind != shapeOpaque && s.Kind != shapeUnknown
}

// describe renders a shape compactly for the report.
func (s *shape) describe() string {
	if s == nil {
		return "?"
	}
	switch s.Kind {
	case shapeVoid:
		return "void"
	case shapePrimitive:
		if s.Prim == "" {
			return "primitive"
		}
		return s.Prim
	case shapeArray:
		return "array<" + s.Item.describe() + ">"
	case shapeObject:
		names := make([]string, 0, len(s.Fields))
		for _, f := range s.Fields {
			name := f.Name
			if f.Optional {
				name += "?"
			}
			names = append(names, name)
		}
		return "{" + strings.Join(names, ", ") + "}"
	case shapeUnion:
		return fmt.Sprintf("union(%d)", s.Unions)
	case shapeOpaque:
		return "opaque"
	default:
		if s.Note != "" {
			return "unresolved(" + s.Note + ")"
		}
		return "unresolved"
	}
}

// fieldNames lists object field names, in declaration order.
func (s *shape) fieldNames() []string {
	if s == nil || s.Kind != shapeObject {
		return nil
	}
	out := make([]string, 0, len(s.Fields))
	for _, f := range s.Fields {
		out = append(out, f.Name)
	}
	return out
}

// shapeDiff is one mismatch between the DSH shape and the Go shape.
type shapeDiff struct {
	Path   string // "" for the root, "info.shell" for nested fields
	Detail string
	// Soft marks a difference that cannot break the wire contract on its own:
	// presence hints (omitempty vs required) and extra fields the DSH schema
	// explicitly allows. Soft differences are reported but never fail the gate.
	Soft bool
}

// compareShapes compares two shapes by wire meaning. Comparable top-level kinds
// must agree; object members are compared by name set (field order on the wire
// is irrelevant) and then recursively. A DSH union is checked one-way: every
// field an alternative declares must exist on the Go object, which is how a
// single Go struct stands in for a tagged frame union. An opaque or unresolved
// side at any level stops that branch without a difference and is recorded in
// skipped instead.
func compareShapes(path string, dsh, goSide *shape, skipped *[]string, depth int, inUnion bool) []shapeDiff {
	if depth > 14 {
		*skipped = append(*skipped, path+"（嵌套过深，未继续比对）")
		return nil
	}
	if dsh.Kind == shapeUnion {
		return compareUnionShapes(path, dsh, goSide, skipped, depth)
	}
	if !dsh.isComparable() || !goSide.isComparable() {
		*skipped = append(*skipped, path+"（"+dsh.describe()+" vs "+goSide.describe()+"）")
		return nil
	}
	if dsh.Kind != goSide.Kind {
		return []shapeDiff{{Path: path, Detail: "种类不同：DSH " + dsh.describe() + "，Go " + goSide.describe()}}
	}
	switch dsh.Kind {
	case shapeVoid:
		return nil
	case shapePrimitive:
		if dsh.Prim != "" && goSide.Prim != "" && dsh.Prim != goSide.Prim {
			return []shapeDiff{{Path: path, Detail: "类型不同：DSH " + dsh.Prim + "，Go " + goSide.Prim}}
		}
		return nil
	case shapeArray:
		return compareShapes(joinPath(path, "[]"), dsh.Item, goSide.Item, skipped, depth+1, inUnion)
	case shapeObject:
		return compareObjectShapes(path, dsh, goSide, skipped, depth, inUnion)
	}
	return nil
}

// compareUnionShapes checks that the Go object covers every field the union's
// alternatives declare. Extra Go fields are expected (one struct for a tagged
// union) and are not reported; missing ones are.
func compareUnionShapes(path string, dsh, goSide *shape, skipped *[]string, depth int) []shapeDiff {
	// `T | null` is how DSH spells a nullable value; compare it as T.
	nonNull := make([]*shape, 0, len(dsh.Union))
	for _, alt := range dsh.Union {
		if alt != nil && alt.Kind == shapePrimitive && alt.Prim == "null" {
			continue
		}
		nonNull = append(nonNull, alt)
	}
	if len(nonNull) == 1 && nonNull[0] != nil {
		return compareShapes(path, nonNull[0], goSide, skipped, depth+1, true)
	}
	if len(nonNull) > 1 {
		sameKind, samePrim, uniform := true, true, true
		for _, alt := range nonNull {
			if alt == nil || alt.Kind != nonNull[0].Kind {
				sameKind = false
				break
			}
			if alt.Kind == shapePrimitive && alt.Prim != nonNull[0].Prim {
				samePrim = false
			}
			if alt.Kind == shapeUnion || alt.Kind == shapeUnknown || alt.Kind == shapeOpaque {
				uniform = false
			}
		}
		if sameKind && samePrim && uniform && nonNull[0].Kind == shapePrimitive {
			return compareShapes(path, nonNull[0], goSide, skipped, depth+1, true)
		}
	}
	if goSide == nil || goSide.Kind != shapeObject {
		*skipped = append(*skipped, path+"（DSH "+dsh.describe()+" vs Go "+goSide.describe()+"）")
		return nil
	}
	goByName := map[string]shapeField{}
	for _, f := range goSide.Fields {
		goByName[f.Name] = f
	}
	var diffs []shapeDiff
	missing := map[string]bool{}
	var missingOrder []string
	var missingOptional []string
	visited := map[string]bool{}
	*skipped = append(*skipped, path+"（DSH 联合类型，按分支覆盖检查）")
	for _, alt := range dsh.Union {
		if alt == nil || alt.Kind != shapeObject {
			continue
		}
		for _, f := range alt.Fields {
			other, ok := goByName[f.Name]
			if !ok {
				if f.Optional {
					missingOptional = append(missingOptional, f.Name)
					continue
				}
				if !missing[f.Name] {
					missing[f.Name] = true
					missingOrder = append(missingOrder, f.Name)
				}
				continue
			}
			if visited[f.Name] {
				continue
			}
			visited[f.Name] = true
			diffs = append(diffs, compareShapes(joinPath(path, f.Name), f.Shape, other.Shape, skipped, depth+1, true)...)
		}
	}
	if len(missingOrder) > 0 {
		diffs = append(diffs, shapeDiff{Path: path, Detail: "联合分支必有的字段 Go 未覆盖：" + strings.Join(missingOrder, ", ")})
	}
	if len(missingOptional) > 0 {
		diffs = append(diffs, shapeDiff{
			Path:   path,
			Detail: "联合分支可能出现的字段 Go 未覆盖（optional）：" + strings.Join(dedupe(missingOptional), ", "),
			Soft:   true,
		})
	}
	return diffs
}

func compareObjectShapes(path string, dsh, goSide *shape, skipped *[]string, depth int, inUnion bool) []shapeDiff {
	var diffs []shapeDiff
	goByName := map[string]shapeField{}
	for _, f := range goSide.Fields {
		goByName[f.Name] = f
	}
	dshByName := map[string]shapeField{}
	for _, f := range dsh.Fields {
		dshByName[f.Name] = f
	}
	var onlyDSH, onlyDSHOptional, onlyGo []string
	for _, f := range dsh.Fields {
		if _, ok := goByName[f.Name]; !ok {
			if f.Optional {
				onlyDSHOptional = append(onlyDSHOptional, f.Name)
				continue
			}
			onlyDSH = append(onlyDSH, f.Name)
		}
	}
	for _, f := range goSide.Fields {
		if _, ok := dshByName[f.Name]; !ok {
			onlyGo = append(onlyGo, f.Name)
		}
	}
	if len(onlyDSH) > 0 {
		diffs = append(diffs, shapeDiff{Path: path, Detail: "DSH 必有但 Go 没有：" + strings.Join(onlyDSH, ", ")})
	}
	if len(onlyDSHOptional) > 0 {
		// An optional DSH field the Go type cannot produce is still a gap: the
		// frontend merely tolerates its absence.
		diffs = append(diffs, shapeDiff{
			Path:   path,
			Detail: "DSH 可能出现的字段 Go 没有（optional）：" + strings.Join(onlyDSHOptional, ", "),
			Soft:   true,
		})
	}
	if len(onlyGo) > 0 {
		diffs = append(diffs, shapeDiff{
			Path:   path,
			Detail: "仅 Go 有字段：" + strings.Join(onlyGo, ", "),
			Soft:   dsh.Open,
		})
	}
	for _, f := range dsh.Fields {
		other, ok := goByName[f.Name]
		if !ok {
			continue
		}
		// Presence hints are reported but not gating: Go encodes union variants
		// and conditionally present fields with omitempty, and the value is
		// still on the wire whenever it exists.
		// A Go struct standing in for a DSH union carries every variant's fields
		// and marks the variant-only ones omitempty, so presence hints inside a
		// union branch never break the wire on their own.
		switch {
		case f.Optional && !other.Optional:
			// Go always sends a key the browser only sometimes expects.
			diffs = append(diffs, shapeDiff{Path: joinPath(path, f.Name), Detail: "DSH 可缺省，Go 总是发送", Soft: true})
		case !f.Optional && other.Optional:
			soft := inUnion
			detail := "DSH 必填，Go 标了 omitempty（可能不发送该键）"
			if soft {
				detail = "DSH 联合分支里必填，Go 标了 omitempty（该分支本应总带此键）"
			}
			diffs = append(diffs, shapeDiff{Path: joinPath(path, f.Name), Detail: detail, Soft: soft})
		}
		diffs = append(diffs, compareShapes(joinPath(path, f.Name), f.Shape, other.Shape, skipped, depth+1, inUnion)...)
	}
	return diffs
}

func dedupe(names []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func joinPath(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}
