package dsl

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"text/template/parse"
)

// 打印模板的引用检查（第 5.22 节，ADR-087）：对象、展开字段、明细关系、角色、样式与模板语法；
// 模板中 .record.<字段> 引用了对象没有的字段时给出警告（不阻止发布）。

// MaxPrintCSS 是打印模板样式的长度上限。
const MaxPrintCSS = 16 << 10

var (
	cssImport = regexp.MustCompile(`(?i)@import`)
	cssURL    = regexp.MustCompile(`(?i)url\(\s*['"]?\s*([^'")\s]*)`)
	cssBad    = regexp.MustCompile(`(?i)</style|expression\s*\(|javascript:|behavior\s*:`)
)

// CheckPrintCSS 检查打印样式：长度、@import、url() 只允许 data: 地址、不能结束 style 元素或使用脚本式表达式。
// 返回的错误消息直接展示给用户。
func CheckPrintCSS(css string) error {
	if len(css) > MaxPrintCSS {
		return fmt.Errorf("样式长度 %d 超过 %d 字节", len(css), MaxPrintCSS)
	}
	if cssImport.MatchString(css) {
		return fmt.Errorf("样式中不能使用 @import")
	}
	for _, m := range cssURL.FindAllStringSubmatch(css, -1) {
		if !strings.HasPrefix(strings.ToLower(m[1]), "data:") {
			return fmt.Errorf("样式中的 url() 只能是 data: 地址，不能引用外部资源 %q", m[1])
		}
	}
	if m := cssBad.FindString(css); m != "" {
		return fmt.Errorf("样式中不能出现 %q", m)
	}
	return nil
}

// printFuncs 是解析模板所用的函数表：打印函数与 text/template 的内置函数。
func printFuncs() map[string]any {
	m := map[string]any{}
	for _, n := range PrintFuncNames {
		m[n] = true
	}
	for _, n := range []string{"and", "or", "not", "len", "index", "slice", "print", "printf", "println",
		"eq", "ne", "lt", "le", "gt", "ge", "html", "js", "urlquery", "call"} {
		m[n] = true
	}
	return m
}

// parsePrint 解析模板；错误消息带 "模板" 字样，便于定位。
func parsePrint(name, src string) (*parse.Tree, error) {
	trees, err := parse.Parse(name, src, "", "", printFuncs())
	if err != nil {
		return nil, fmt.Errorf("模板语法错误：%s", strings.TrimPrefix(err.Error(), "template: "))
	}
	return trees[name], nil
}

// printFieldRefs 返回模板引用的记录字段（第一层，去重排序）：record 模式为 .record.<字段>；
// list 模式为 {{range .records}} 内直接写的 .<字段>。
func printFieldRefs(src, mode string) ([]string, error) {
	t, err := parsePrint("body", src)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var walk func(n parse.Node, inRecords bool)
	walkPipe := func(p *parse.PipeNode, inRecords bool) {
		if p == nil {
			return
		}
		for _, c := range p.Cmds {
			for _, a := range c.Args {
				walk(a, inRecords)
			}
		}
	}
	walk = func(n parse.Node, inRecords bool) {
		switch x := n.(type) {
		case *parse.ListNode:
			if x == nil {
				return
			}
			for _, c := range x.Nodes {
				walk(c, inRecords)
			}
		case *parse.ActionNode:
			walkPipe(x.Pipe, inRecords)
		case *parse.PipeNode:
			walkPipe(x, inRecords)
		case *parse.CommandNode:
			for _, a := range x.Args {
				walk(a, inRecords)
			}
		case *parse.FieldNode:
			switch {
			case mode == "list" && inRecords:
				seen[x.Ident[0]] = true
			case mode != "list" && len(x.Ident) >= 2 && x.Ident[0] == "record":
				seen[x.Ident[1]] = true
			}
		case *parse.IfNode:
			walkPipe(x.Pipe, inRecords)
			walk(x.List, inRecords)
			walk(x.ElseList, inRecords)
		case *parse.WithNode:
			walkPipe(x.Pipe, inRecords)
			// with 改变了 "."，内部的 .<字段> 不再是记录字段
			walk(x.List, false)
			walk(x.ElseList, inRecords)
		case *parse.RangeNode:
			walkPipe(x.Pipe, inRecords)
			records := isRecordsPipe(x.Pipe)
			walk(x.List, mode == "list" && records)
			walk(x.ElseList, inRecords)
		}
	}
	walk(t.Root, false)
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// isRecordsPipe 报告 range 的对象是否为 .records。
func isRecordsPipe(p *parse.PipeNode) bool {
	if p == nil || len(p.Cmds) != 1 || len(p.Cmds[0].Args) != 1 {
		return false
	}
	f, ok := p.Cmds[0].Args[0].(*parse.FieldNode)
	return ok && len(f.Ident) == 1 && f.Ident[0] == "records"
}

func (v *validator) checkPrintRefs(pt *PrintTemplate) {
	d := v.doc(pt)
	sp := pt.Spec
	o := v.app.Object(sp.Object)
	if o == nil {
		v.refErr(d, "/spec/object", "对象 %q 不存在", sp.Object)
		return
	}
	if v.customActionsOf(o)["print"] {
		v.refErr(d, "/spec/object", "对象 %s 有名为 print 的流转或动作，与打印能力 %s.print 冲突，请改名", o.Metadata.Name, o.Metadata.Name)
	}
	for i, n := range sp.Expand {
		ptr := fmt.Sprintf("/spec/expand/%d", i)
		f := o.Field(n)
		if f == nil {
			v.refErr(d, ptr, "对象 %s 没有字段 %q", o.Metadata.Name, n)
			continue
		}
		if lt, _ := f.LogicalType(); lt != TypeRef {
			v.refErr(d, ptr, "expand 只能是 ref 字段，%q 是 %s（人员、部门字段自动带出姓名与名称）", n, lt)
		}
	}
	for i, n := range sp.Lines {
		rel, ok := o.Spec.Relations[n]
		if !ok || !rel.Composition {
			v.refErr(d, fmt.Sprintf("/spec/lines/%d", i), "%q 不是对象 %s 的组成关系（明细）", n, o.Metadata.Name)
		}
	}
	for i, r := range sp.Roles {
		if v.app.Role(r) == nil {
			v.refErr(d, fmt.Sprintf("/spec/roles/%d", i), "角色 %q 不存在", r)
		}
	}
	if err := CheckPrintCSS(sp.CSS); err != nil {
		v.refErr(d, "/spec/css", "%v", err)
	}
	if _, err := parsePrint("body", sp.Body); err != nil {
		v.refErr(d, "/spec/body", "%v", err)
	} else if refs, err := printFieldRefs(sp.Body, sp.PrintMode()); err == nil {
		var missing []string
		for _, n := range refs {
			if !hasField(o, n) && n != "id" {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			v.warnf(CodeReference, d, "/spec/body", "模板引用了对象 %s 没有的字段：%s（打印时为空）",
				o.Metadata.Name, strings.Join(missing, "、"))
		}
	}
	if sp.Watermark != "" {
		if _, err := parsePrint("watermark", sp.Watermark); err != nil {
			v.refErr(d, "/spec/watermark", "%v", err)
		}
	}
}
