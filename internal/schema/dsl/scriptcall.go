package dsl

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"
)

// checkScriptCalls 检查脚本中 ctx.call 写死的能力 ID 与参数（第 5.16 节第 5 步，ADR-509）：
// 能力存在（本应用能力按草稿推出，其他能力按注册表快照）、参数符合能力的 inputSchema。
// 运行时计算的能力 ID、参数中的变量与表达式不检查；错误定位到脚本中的行。
func (v *validator) checkScriptCalls(s *Script) {
	src := s.Spec.Source
	if src == "" || !strings.Contains(src, "call") {
		return
	}
	prog, err := parser.ParseFile(nil, s.Metadata.Name+".js", src, 0)
	if err != nil {
		return // 语法错误已在第 3 步报告
	}
	d := v.doc(s)
	own := v.ownTools()
	at := func(idx int) (int, int) {
		p := prog.File.Position(idx)
		return v.scriptLine(d, p.Line), p.Column
	}
	walkJS(reflect.ValueOf(prog), func(call *ast.CallExpression) {
		dot, ok := call.Callee.(*ast.DotExpression)
		if !ok || dot.Identifier.Name != "call" {
			return
		}
		if id, ok := dot.Left.(*ast.Identifier); !ok || id.Name != "ctx" {
			return
		}
		line, col := at(int(call.LeftParenthesis))
		if len(call.ArgumentList) == 0 {
			v.errorAt(CodeReference, d, "/spec/source", line, col, "第 %d 行：ctx.call 缺少能力 ID（第一个参数，例如 \"%s.<对象>.query\"）", line-v.scriptLine(d, 0), v.app.Key)
			return
		}
		capID, ok := jsString(call.ArgumentList[0])
		if !ok {
			return // 运行时计算的能力 ID
		}
		rel := line - v.scriptLine(d, 0)
		var schema []byte
		known := false
		if v.app.Key != "" && strings.HasPrefix(capID, v.app.Key+".") {
			if _, known = own[capID]; !known {
				v.errorAt(CodeReference, d, "/spec/source", line, col, "第 %d 行：ctx.call 调用的能力 %s 不存在", rel, capID)
				return
			}
			schema = v.ownInputSchemas()[capID]
		} else if v.opts.Capabilities != nil {
			info, ok := v.opts.Capabilities.CapabilityInfo(capID)
			if !ok {
				v.errorAt(CodeReference, d, "/spec/source", line, col, "第 %d 行：ctx.call 调用的能力 %s 不存在", rel, capID)
				return
			}
			schema = info.Input
		}
		if len(call.ArgumentList) < 2 || len(schema) == 0 {
			return
		}
		args := jsValue(call.ArgumentList[1])
		if s, isStr := args.(string); isStr && strings.HasPrefix(s, "${") {
			return // 变量或表达式
		}
		if _, ok := args.(map[string]any); !ok {
			v.errorAt(CodeCallArgs, d, "/spec/source", line, col, "第 %d 行：ctx.call(%q) 的参数必须是对象（键值对）", rel, capID)
			return
		}
		before := len(v.ds)
		v.checkArgsSchema(d, "/spec/source", args, capID, schema)
		for i := before; i < len(v.ds); i++ { // 定位到脚本中的行，参数路径写进消息
			dg := &v.ds[i]
			if p := strings.TrimPrefix(dg.Path, "/spec/source"); p != "" {
				dg.Message = fmt.Sprintf("第 %d 行（参数 %s）：%s", rel, p, dg.Message)
			} else {
				dg.Message = fmt.Sprintf("第 %d 行：%s", rel, dg.Message)
			}
			dg.Path, dg.Line, dg.Column = "/spec/source", line, col
		}
	})
}

// scriptLine 把脚本中的第 n 行（从 1 起；0 表示 source 起始行之前一行）换算为整个输入中的行号。
// source 为块标量（| 或 >）时，脚本第 1 行是指示符的下一行。
func (v *validator) scriptLine(d *Document, n int) int {
	p := d.Pos("/spec/source")
	lines := strings.Split(d.Source, "\n")
	base := p.Line
	if i := p.Line - d.StartLine; i >= 0 && i < len(lines) {
		t := strings.TrimSpace(lines[i])
		if strings.HasSuffix(t, "|") || strings.HasSuffix(t, "|-") || strings.HasSuffix(t, "|+") || strings.HasSuffix(t, ">") || strings.HasSuffix(t, ">-") {
			return base + n
		}
	}
	if n == 0 {
		return base - 1
	}
	return base + n - 1
}

// errorAt 追加一条指定行列的错误。
func (v *validator) errorAt(code string, d *Document, ptr string, line, col int, format string, args ...any) {
	v.errorf(code, d, ptr, format, args...)
	v.ds[len(v.ds)-1].Line, v.ds[len(v.ds)-1].Column = line, col
}

// walkJS 遍历 goja 语法树，对每个函数调用表达式调用 fn。
func walkJS(x reflect.Value, fn func(*ast.CallExpression)) {
	switch x.Kind() {
	case reflect.Interface:
		if !x.IsNil() {
			walkJS(x.Elem(), fn)
		}
	case reflect.Pointer:
		if x.IsNil() {
			return
		}
		if c, ok := x.Interface().(*ast.CallExpression); ok {
			fn(c)
		}
		walkJS(x.Elem(), fn)
	case reflect.Struct:
		for i := 0; i < x.NumField(); i++ {
			if f := x.Type().Field(i); f.IsExported() {
				walkJS(x.Field(i), fn)
			}
		}
	case reflect.Slice:
		for i := 0; i < x.Len(); i++ {
			walkJS(x.Index(i), fn)
		}
	}
}

// jsString 返回字符串字面量或不含插值的模板字面量的值。
func jsString(e ast.Expression) (string, bool) {
	switch t := e.(type) {
	case *ast.StringLiteral:
		return t.Value.String(), true
	case *ast.TemplateLiteral:
		if t.Tag == nil && len(t.Expressions) == 0 && len(t.Elements) == 1 {
			return t.Elements[0].Parsed.String(), true
		}
	}
	return "", false
}

// jsValue 把字面量表达式转换为 JSON 值；不是字面量的部分（变量、调用、展开等）换成 "${ js }"，按运行时计算处理。
func jsValue(e ast.Expression) any {
	const unknown = "${ js }"
	if s, ok := jsString(e); ok {
		return s
	}
	switch t := e.(type) {
	case *ast.NumberLiteral:
		switch n := t.Value.(type) {
		case int64:
			return n
		case float64:
			return n
		}
	case *ast.BooleanLiteral:
		return t.Value
	case *ast.NullLiteral:
		return nil
	case *ast.ArrayLiteral:
		out := make([]any, len(t.Value))
		for i, x := range t.Value {
			if x == nil {
				return unknown
			}
			if _, spread := x.(*ast.SpreadElement); spread {
				return unknown
			}
			out[i] = jsValue(x)
		}
		return out
	case *ast.ObjectLiteral:
		out := make(map[string]any, len(t.Value))
		for _, p := range t.Value {
			if ps, ok := p.(*ast.PropertyShort); ok { // {id}：值是变量
				out[ps.Name.Name.String()] = unknown
				continue
			}
			kp, ok := p.(*ast.PropertyKeyed)
			if !ok || kp.Computed || kp.Kind != ast.PropertyKindValue {
				return unknown // 展开、getter 等：整个对象按运行时计算
			}
			var key string
			switch k := kp.Key.(type) {
			case *ast.StringLiteral:
				key = k.Value.String()
			case *ast.Identifier:
				key = k.Name.String()
			case *ast.NumberLiteral:
				key = k.Literal
			default:
				return unknown
			}
			out[key] = jsValue(kp.Value)
		}
		return out
	}
	return unknown
}
