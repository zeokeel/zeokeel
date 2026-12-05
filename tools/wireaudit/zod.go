// Zod schema reader: the fallback when a Typert descriptor has no `jsonSchema`.
//
// The generator emits `jsonSchema` for most values, but writes
// `jsonSchemaError` for the ones JSON Schema cannot express (dictionaries with
// unconstrained values, Uint8Array, ...). The runtime validator is still there:
// every parameter, uplink and result of a descriptor names a hoisted schema
//
//	const _pkg_foo_result$schema = () => (_pkg_foo_result$schema$value ??= z.object({ ... }))
//
// so the shape can be read from that expression instead of being lost. Only the
// literal structure of the zod expression is used; nothing is executed.
package main

import (
	"fmt"
	"strings"
)

// zodNode is one (possibly chained) zod expression.
type zodNode struct {
	// Kind is "z.object", "z.array", "z.union", "z.string", ... or "ref" for a
	// named schema constant.
	Kind     string
	Name     string
	Args     []*zodNode
	Fields   []zodField
	Optional bool
	Open     bool
	Line     int
}

type zodField struct {
	Name string
	Node *zodNode
}

// zodFile holds the hoisted schema constants of one descriptor file.
type zodFile struct {
	exprs map[string]*zodNode
	src   string
}

func newZodFile(toks []jsToken, src string) *zodFile {
	f := &zodFile{exprs: map[string]*zodNode{}, src: src}
	for i := 0; i+1 < len(toks); i++ {
		t := toks[i]
		if !t.ident || !strings.HasSuffix(t.text, "$schema") {
			continue
		}
		if toks[i+1].punct && toks[i+1].text == "=" {
			// const <name>$schema = () => (<name>$schema$value ??= EXPR)
			for j := i + 2; j < len(toks) && j < i+40; j++ {
				if toks[j].punct && toks[j].text == "??=" {
					p := &zodParser{toks: toks, i: j + 1}
					node, err := p.expression()
					if err == nil && node != nil {
						f.exprs[t.text] = node
					}
					break
				}
				if toks[j].punct && toks[j].text == ";" {
					break
				}
			}
		}
	}
	return f
}

// lookup resolves a named schema constant.
func (f *zodFile) lookup(name string) *zodNode {
	return f.exprs[name]
}

type zodParser struct {
	toks []jsToken
	i    int
}

func (p *zodParser) peekPunct(text string) bool {
	if p.i >= len(p.toks) {
		return false
	}
	t := p.toks[p.i]
	return t.punct && t.text == text
}

// expression parses one zod expression including method chaining.
func (p *zodParser) expression() (*zodNode, error) {
	node, err := p.primary()
	if err != nil {
		return nil, err
	}
	for p.peekPunct(".") {
		p.i++
		if p.i >= len(p.toks) || !p.toks[p.i].ident {
			return nil, fmt.Errorf("line %d: expected a method name after '.'", p.toks[p.i-1].line)
		}
		name := p.toks[p.i].text
		line := p.toks[p.i].line
		p.i++
		var args []*zodNode
		if p.peekPunct("(") {
			args, err = p.callArgs()
			if err != nil {
				return nil, err
			}
		}
		node = applyZodModifier(node, name, args, line)
	}
	return node, nil
}

func (p *zodParser) primary() (*zodNode, error) {
	if p.i >= len(p.toks) {
		return nil, fmt.Errorf("unexpected end of input")
	}
	t := p.toks[p.i]
	switch {
	case t.punct && t.text == "{":
		fields, err := p.objectLiteral()
		if err != nil {
			return nil, err
		}
		return &zodNode{Kind: "objectLit", Fields: fields, Line: t.line, Open: true}, nil
	case t.punct && t.text == "[":
		items, err := p.arrayLiteral()
		if err != nil {
			return nil, err
		}
		return &zodNode{Kind: "arrayLit", Args: items, Line: t.line}, nil
	case t.punct && t.text == "(":
		p.i++
		node, err := p.expression()
		if err != nil {
			return nil, err
		}
		if !p.peekPunct(")") {
			return nil, fmt.Errorf("line %d: expected ')'", t.line)
		}
		p.i++
		return node, nil
	case t.ident:
		p.i++
		if p.peekPunct("(") {
			args, err := p.callArgs()
			if err != nil {
				return nil, err
			}
			return &zodNode{Kind: "call", Name: t.text, Args: args, Line: t.line, Open: true}, nil
		}
		return &zodNode{Kind: "ref", Name: t.text, Line: t.line, Open: true}, nil
	default:
		p.i++
		return &zodNode{Kind: "literal", Name: t.text, Line: t.line}, nil
	}
}

func (p *zodParser) callArgs() ([]*zodNode, error) {
	if !p.peekPunct("(") {
		return nil, fmt.Errorf("expected '('")
	}
	p.i++
	var args []*zodNode
	for {
		if p.i >= len(p.toks) {
			return nil, fmt.Errorf("unterminated call")
		}
		if p.peekPunct(")") {
			p.i++
			return args, nil
		}
		if p.peekPunct(",") {
			p.i++
			continue
		}
		node, err := p.expression()
		if err != nil {
			return nil, err
		}
		args = append(args, node)
	}
}

func (p *zodParser) objectLiteral() ([]zodField, error) {
	if !p.peekPunct("{") {
		return nil, fmt.Errorf("expected '{'")
	}
	p.i++
	var fields []zodField
	for {
		if p.i >= len(p.toks) {
			return nil, fmt.Errorf("unterminated object literal")
		}
		if p.peekPunct("}") {
			p.i++
			return fields, nil
		}
		if p.peekPunct(",") {
			p.i++
			continue
		}
		t := p.toks[p.i]
		if t.punct {
			return nil, fmt.Errorf("line %d: unexpected %q in object literal", t.line, t.text)
		}
		p.i++
		if !p.peekPunct(":") {
			return nil, fmt.Errorf("line %d: expected ':' after %q", t.line, t.text)
		}
		p.i++
		node, err := p.expression()
		if err != nil {
			return nil, err
		}
		fields = append(fields, zodField{Name: t.text, Node: node})
	}
}

func (p *zodParser) arrayLiteral() ([]*zodNode, error) {
	if !p.peekPunct("[") {
		return nil, fmt.Errorf("expected '['")
	}
	p.i++
	var items []*zodNode
	for {
		if p.i >= len(p.toks) {
			return nil, fmt.Errorf("unterminated array literal")
		}
		if p.peekPunct("]") {
			p.i++
			return items, nil
		}
		if p.peekPunct(",") {
			p.i++
			continue
		}
		node, err := p.expression()
		if err != nil {
			return nil, err
		}
		items = append(items, node)
	}
}

// applyZodModifier folds one chained call into the node it applies to.
func applyZodModifier(node *zodNode, name string, args []*zodNode, line int) *zodNode {
	switch {
	case node.Kind == "ref" && node.Name == "z":
		// z.<constructor>(...) — the namespace call is the node itself.
		kind := "z." + name
		out := &zodNode{Kind: kind, Name: name, Args: args, Line: line, Open: true}
		if name == "object" && len(args) == 1 && args[0].Kind == "objectLit" {
			out.Fields = args[0].Fields
			out.Open = true
		}
		return out
	case node.Kind == "ref" && name == "and" && len(args) == 1:
		return &zodNode{Kind: "z.intersection", Args: []*zodNode{node, args[0]}, Line: line, Open: true}
	}
	switch name {
	case "optional":
		node.Optional = true
	case "array":
		if len(args) == 0 {
			return &zodNode{Kind: "z.array", Args: []*zodNode{node}, Line: line, Open: true}
		}
	case "and":
		if len(args) == 1 {
			return &zodNode{Kind: "z.intersection", Args: []*zodNode{node, args[0]}, Line: line, Open: true}
		}
	case "strict", "strip":
		node.Open = false
	case "passthrough":
		node.Open = true
	}
	return node
}

// shape converts a zod node into the wire shape it validates.
func (f *zodFile) shape(n *zodNode, depth int) *shape {
	if n == nil || depth > 6 {
		return &shape{Kind: shapeUnknown, Note: "zod 表达式无法解析"}
	}
	switch n.Kind {
	case "ref":
		if n.Name == "z" {
			return &shape{Kind: shapeUnknown, Note: "zod 命名空间"}
		}
		if target := f.lookup(n.Name); target != nil && target != n {
			return f.shape(target, depth+1)
		}
		return &shape{Kind: shapeUnknown, Note: "外部 schema " + n.Name}
	case "z.object":
		out := &shape{Kind: shapeObject, Open: n.Open}
		for _, field := range n.Fields {
			out.Fields = append(out.Fields, shapeField{
				Name:     field.Name,
				Optional: field.Node != nil && field.Node.Optional,
				Shape:    f.shape(field.Node, depth+1),
			})
		}
		return out
	case "z.record", "z.map":
		return &shape{Kind: shapeOpaque}
	case "z.array":
		if len(n.Args) == 0 {
			return &shape{Kind: shapeUnknown, Note: "z.array 没有元素类型"}
		}
		return &shape{Kind: shapeArray, Item: f.shape(n.Args[0], depth+1)}
	case "z.tuple", "z.instanceof", "z.lazy", "z.date", "z.bigint", "z.set", "z.promise":
		return &shape{Kind: shapeOpaque}
	case "z.json", "z.any", "z.unknown":
		return &shape{Kind: shapeOpaque}
	case "z.never":
		return &shape{Kind: shapeUnknown, Note: "z.never"}
	case "z.string", "z.emoji", "z.email", "z.url", "z.uuid", "z.iso", "z.time", "z.duration", "z.base64":
		return &shape{Kind: shapePrimitive, Prim: "string"}
	case "z.number", "z.int", "z.nan":
		return &shape{Kind: shapePrimitive, Prim: "number"}
	case "z.boolean":
		return &shape{Kind: shapePrimitive, Prim: "boolean"}
	case "z.null":
		return &shape{Kind: shapePrimitive, Prim: "null"}
	case "z.void", "z.undefined":
		return &shape{Kind: shapeVoid}
	case "z.union":
		if len(n.Args) == 0 {
			return &shape{Kind: shapeUnknown, Note: "z.union 没有分支"}
		}
		alts := n.Args
		if len(alts) == 1 && alts[0].Kind == "arrayLit" {
			alts = alts[0].Args
		}
		out := &shape{Kind: shapeUnion, Unions: len(alts)}
		for _, alt := range alts {
			out.Union = append(out.Union, f.shape(alt, depth+1))
		}
		return out
	case "z.intersection":
		if len(n.Args) != 2 {
			return &shape{Kind: shapeOpaque}
		}
		left, right := f.shape(n.Args[0], depth+1), f.shape(n.Args[1], depth+1)
		return mergeIntersection(left, right)
	case "z.literal":
		if len(n.Args) == 0 {
			return &shape{Kind: shapeUnknown, Note: "z.literal 没有值"}
		}
		v := n.Args[0]
		if v.Kind != "literal" {
			return &shape{Kind: shapeOpaque}
		}
		switch strings.ToLower(v.Name) {
		case "null":
			return &shape{Kind: shapePrimitive, Prim: "null"}
		case "true", "false":
			return &shape{Kind: shapePrimitive, Prim: "boolean"}
		}
		if looksLikeNumber(v.Name) {
			return &shape{Kind: shapePrimitive, Prim: "number"}
		}
		return &shape{Kind: shapePrimitive, Prim: "string"}
	}
	return &shape{Kind: shapeUnknown, Note: n.Kind}
}

// mergeIntersection combines the two object sides of a zod intersection.
func mergeIntersection(left, right *shape) *shape {
	if left.Kind != shapeObject || right.Kind != shapeObject {
		return &shape{Kind: shapeOpaque}
	}
	out := &shape{Kind: shapeObject, Open: left.Open || right.Open}
	byName := map[string]int{}
	add := func(fields []shapeField) {
		for _, f := range fields {
			if i, ok := byName[f.Name]; ok {
				out.Fields[i].Optional = out.Fields[i].Optional && f.Optional
				continue
			}
			byName[f.Name] = len(out.Fields)
			out.Fields = append(out.Fields, f)
		}
	}
	add(left.Fields)
	add(right.Fields)
	return out
}
