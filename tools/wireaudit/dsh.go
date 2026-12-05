// DSH side of the audit: the generated Typert descriptors in the published npm
// packages are the final authority for the wire format (docs/PORTING.md §5).
//
// Every package that declares Remote methods ships
//
//	frontend/node_modules/@deepseek-ai/<pkg>/lib/typert.remote-client.js
//	frontend/node_modules/@deepseek-ai/<pkg>/lib/typert.host.js
//
// with a `createTypertRemoteInfo({ package, methods: { 'ns/method': {...} } })`
// literal. That literal is read here in full: method names, parameter order and
// wire names, the result JSON schema, and the recorded source location.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type dshParam struct {
	Name       string
	Wire       string // wire field, defaults to Name
	Source     string // "json" or "lookup"
	Lookup     string
	TypeSymbol string
	Shape      *shape
}

type dshMethod struct {
	Endpoint   string
	Namespace  string
	Method     string
	Package    string
	Faces      []string
	Service    string
	Mode       string
	Params     []dshParam
	Result     *shape
	ResultType string
	LibFile    string // repo-relative path of the descriptor file
	LibLine    int    // line of the method key
	SourceLoc  string // recorded DSH TypeScript source location
	// ZodFallbacks lists the parts whose shape had to be read from the runtime
	// zod schema because the descriptor carried no jsonSchema.
	ZodFallbacks []string
}

// wireName is the key this parameter occupies in the wire `args` object.
func (p dshParam) wireName() string {
	if p.Wire != "" {
		return p.Wire
	}
	return p.Name
}

type dshProblem struct {
	File   string
	Line   int
	Reason string
}

// scanDSH reads every Typert descriptor under root and returns the methods it
// could parse plus an explicit list of the things it could not.
func scanDSH(root string) ([]*dshMethod, []dshProblem, error) {
	patterns := []string{
		filepath.Join(root, "*", "lib", "typert.remote-client.js"),
		filepath.Join(root, "*", "lib", "typert.host.js"),
	}
	var files []string
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, matches...)
	}
	if len(files) == 0 {
		return nil, nil, fmt.Errorf("no Typert descriptors under %s (run `make frontend` first)", root)
	}
	sort.Strings(files)

	var methods []*dshMethod
	var problems []dshProblem
	for _, path := range files {
		face := "client"
		if strings.HasSuffix(path, "typert.host.js") {
			face = "host"
		}
		found, err := parseDSHFile(path, face)
		if err != nil {
			problems = append(problems, dshProblem{File: relToRepo(path), Reason: err.Error()})
			continue
		}
		methods = append(methods, found...)
	}
	return mergeDSHMethods(methods, &problems), problems, nil
}

func parseDSHFile(path, face string) ([]*dshMethod, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	toks, err := tokenizeJS(src)
	if err != nil {
		return nil, err
	}
	rel := relToRepo(path)
	zod := newZodFile(toks, string(src))
	var out []*dshMethod
	var bad []string
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if !t.ident || t.text != "createTypertRemoteInfo" {
			continue
		}
		// Expect `(` then the descriptor object.
		if i+2 >= len(toks) || !toks[i+1].punct || toks[i+1].text != "(" || !toks[i+2].punct || toks[i+2].text != "{" {
			continue
		}
		info, _, err := parseJSValueAt(toks, i+2)
		if err != nil {
			return nil, fmt.Errorf("line %d: %v", toks[i+2].line, err)
		}
		methodList := info.obj("methods")
		if methodList == nil {
			// Not a Remote face: the generator's type model has no `methods`.
			continue
		}
		pkgName := info.str("package")
		for idx, endpoint := range methodList.Keys {
			entry := methodList.Vals[idx]
			m, err := parseDSHMethod(pkgName, endpoint, entry, rel, methodList.KeyLines[idx], zod)
			if err != nil {
				bad = append(bad, fmt.Sprintf("line %d: method %q: %v", methodList.KeyLines[idx], endpoint, err))
				continue
			}
			m.Faces = []string{face}
			out = append(out, m)
		}
	}
	if len(bad) > 0 {
		return out, fmt.Errorf("无法解析 %d 个方法：%s", len(bad), strings.Join(bad, "；"))
	}
	return out, nil
}

func parseDSHMethod(pkgName, endpoint string, entry *jsValue, libFile string, libLine int, zod *zodFile) (*dshMethod, error) {
	if entry == nil || entry.Kind != jsObject {
		return nil, fmt.Errorf("method entry is not an object")
	}
	m := &dshMethod{
		Endpoint:  endpoint,
		Package:   pkgName,
		Service:   entry.str("service"),
		LibFile:   libFile,
		LibLine:   libLine,
		Mode:      "unary",
		SourceLoc: describeSourceLocation(entry.obj("sourceLocation")),
	}
	if ns, name, ok := strings.Cut(endpoint, "/"); ok {
		m.Namespace, m.Method = ns, name
	} else {
		return nil, fmt.Errorf("endpoint is not <namespace>/<method>")
	}
	if mode := entry.str("mode"); mode != "" {
		m.Mode = mode
	}

	params := entry.arr("parameters")
	if params != nil {
		for _, pv := range params.Items {
			if pv == nil || pv.Kind != jsObject {
				return nil, fmt.Errorf("parameter is not an object")
			}
			p := dshParam{
				Name:       pv.str("name"),
				Wire:       pv.str("wire"),
				Source:     pv.str("source"),
				Lookup:     pv.str("lookup"),
				TypeSymbol: pv.obj("codec").str("typeSymbol"),
			}
			if p.Name == "" {
				return nil, fmt.Errorf("parameter without a name")
			}
			p.Shape = codecShape(pv.obj("codec"), zod, "参数 "+p.Name, m)
			m.Params = append(m.Params, p)
		}
	}

	result := entry.obj("result")
	if result != nil {
		m.ResultType = result.str("typeSymbol")
		m.Result = codecShape(result, zod, "结果", m)
	} else {
		m.Result = &shape{Kind: shapeVoid}
	}
	if m.Result == nil {
		m.Result = &shape{Kind: shapeUnknown, Note: "结果没有 jsonSchema"}
	}
	return m, nil
}

// codecShape reads one boundary codec: the JSON Schema the generator emitted,
// falling back to the hoisted zod schema named by `create`.
func codecShape(codec *jsValue, zod *zodFile, what string, m *dshMethod) *shape {
	if codec == nil {
		return &shape{Kind: shapeUnknown, Note: "没有 codec"}
	}
	if schema := codec.get("jsonSchema"); schema != nil {
		return shapeFromSchemaString(schema)
	}
	if create := codec.get("create"); create != nil && create.Kind == jsIdent && zod != nil {
		if node := zod.lookup(create.Str); node != nil {
			m.ZodFallbacks = append(m.ZodFallbacks, what)
			return zod.shape(node, 0)
		}
	}
	if reason := codec.str("jsonSchemaError"); reason != "" {
		return &shape{Kind: shapeUnknown, Note: "jsonSchemaError：" + reason}
	}
	return &shape{Kind: shapeUnknown, Note: "没有 jsonSchema"}
}

func describeSourceLocation(loc *jsValue) string {
	if loc == nil {
		return ""
	}
	file := loc.str("file")
	if file == "" {
		return ""
	}
	line := loc.get("line")
	if line == nil || line.Kind != jsNumber {
		return file
	}
	return fmt.Sprintf("%s:%s", file, line.Str)
}

// shapeFromSchemaString turns a `jsonSchema` string into a shape. A missing or
// unreadable schema is opaque rather than an error: the descriptor still tells
// us the method exists, only its shape is unknown.
func shapeFromSchemaString(schema *jsValue) *shape {
	if schema == nil {
		return &shape{Kind: shapeUnknown, Note: "没有 jsonSchema"}
	}
	var sv *jsValue
	switch schema.Kind {
	case jsString:
		parsed, next, err := parseJSValueAt(mustTokenize(schema.Str), 0)
		if err != nil || next == 0 {
			return &shape{Kind: shapeUnknown, Note: "jsonSchema 无法解析"}
		}
		sv = parsed
	case jsObject:
		sv = schema
	default:
		return &shape{Kind: shapeUnknown, Note: "jsonSchema 不是 JSON"}
	}
	return shapeFromSchema(sv, 0)
}

func mustTokenize(s string) []jsToken {
	toks, err := tokenizeJS([]byte(s))
	if err != nil {
		return nil
	}
	return toks
}

// shapeFromSchema reads the JSON Schema subset the Typert generator emits.
func shapeFromSchema(sv *jsValue, depth int) *shape {
	if sv == nil || sv.Kind != jsObject || depth > 8 {
		return &shape{Kind: shapeUnknown, Note: "schema 无法解析"}
	}
	for _, alt := range []string{"oneOf", "anyOf"} {
		if alts := sv.arr(alt); alts != nil {
			out := &shape{Kind: shapeUnion, Unions: len(alts.Items), Note: alt}
			for _, item := range alts.Items {
				out.Union = append(out.Union, shapeFromSchema(item, depth+1))
			}
			return out
		}
	}
	typ := sv.str("type")
	switch typ {
	case "object":
		props := sv.obj("properties")
		if props == nil || len(props.Keys) == 0 {
			return &shape{Kind: shapeOpaque}
		}
		required := map[string]bool{}
		if req := sv.arr("required"); req != nil {
			for _, item := range req.Items {
				if item != nil && item.Kind == jsString {
					required[item.Str] = true
				}
			}
		}
		out := &shape{Kind: shapeObject, Open: true}
		if ap := sv.get("additionalProperties"); ap != nil {
			switch ap.Kind {
			case jsBool:
				out.Open = ap.Bool
			case jsObject:
				out.Open = true
			}
		}
		for i, name := range props.Keys {
			out.Fields = append(out.Fields, shapeField{
				Name:     name,
				Optional: !required[name],
				Shape:    shapeFromSchema(props.Vals[i], depth+1),
			})
		}
		return out
	case "array":
		return &shape{Kind: shapeArray, Item: shapeFromSchema(sv.get("items"), depth+1)}
	case "string":
		return &shape{Kind: shapePrimitive, Prim: "string"}
	case "number", "integer":
		return &shape{Kind: shapePrimitive, Prim: "number"}
	case "boolean":
		return &shape{Kind: shapePrimitive, Prim: "boolean"}
	case "null":
		return &shape{Kind: shapePrimitive, Prim: "null"}
	case "":
		if sv.get("properties") != nil {
			return &shape{Kind: shapeOpaque}
		}
		return &shape{Kind: shapeOpaque}
	}
	return &shape{Kind: shapeUnknown, Note: "schema type " + typ}
}

// mergeDSHMethods joins the client and host faces of one endpoint. Both faces
// are generated from the same model, so a disagreement is itself a finding.
func mergeDSHMethods(methods []*dshMethod, problems *[]dshProblem) []*dshMethod {
	byEndpoint := map[string]*dshMethod{}
	var order []string
	for _, m := range methods {
		existing, ok := byEndpoint[m.Endpoint]
		if !ok {
			byEndpoint[m.Endpoint] = m
			order = append(order, m.Endpoint)
			continue
		}
		existing.Faces = append(existing.Faces, m.Faces...)
		// The client descriptor is the artifact the browser validates with, so
		// it wins both for evidence and for the shape when the two disagree.
		if m.Faces[0] == "client" {
			existing.LibFile, existing.LibLine = m.LibFile, m.LibLine
			existing.SourceLoc = m.SourceLoc
			existing.ZodFallbacks = append(existing.ZodFallbacks, m.ZodFallbacks...)
			if existing.Result == nil || !existing.Result.isComparable() {
				existing.Result = m.Result
			}
			for i := range existing.Params {
				if i < len(m.Params) && !existing.Params[i].Shape.isComparable() {
					existing.Params[i].Shape = m.Params[i].Shape
				}
			}
		}
		if !existing.Result.isComparable() && m.Result.isComparable() {
			existing.Result = m.Result
		}
		if len(existing.Params) == len(m.Params) {
			for i := range existing.Params {
				if !existing.Params[i].Shape.isComparable() && m.Params[i].Shape.isComparable() {
					existing.Params[i].Shape = m.Params[i].Shape
				}
			}
		}
		if len(existing.Params) != len(m.Params) || !sameParamNames(existing.Params, m.Params) ||
			existing.Result.describe() != m.Result.describe() || existing.Mode != m.Mode {
			*problems = append(*problems, dshProblem{
				File:   m.LibFile,
				Line:   m.LibLine,
				Reason: "client 与 host 描述符不一致（" + existing.LibFile + ":" + fmt.Sprint(existing.LibLine) + "）",
			})
		}
	}
	out := make([]*dshMethod, 0, len(order))
	for _, endpoint := range order {
		out = append(out, byEndpoint[endpoint])
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Package != out[j].Package {
			return out[i].Package < out[j].Package
		}
		return out[i].Endpoint < out[j].Endpoint
	})
	return out
}

func sameParamNames(a, b []dshParam) bool {
	for i := range a {
		if a[i].Name != b[i].Name || a[i].wireName() != b[i].wireName() {
			return false
		}
	}
	return true
}
