package dsl

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// checkCallArgs 按目标能力的 inputSchema 检查流程调用的参数（第 5.16 节第 5 步，ADR-505）：
// 字面量按类型、范围、枚举、格式、未知键与必填检查；整值是 ${ … } 的节点（及其子节点）运行时才有值，跳过；
// 整个 args 是表达式时不检查。schema 为空时不检查（目录没有提供定义，兼容旧的目录实现）。
func (v *validator) checkCallArgs(d *Document, taskPtr string, with map[string]any, capID string, schema json.RawMessage) {
	if len(schema) == 0 {
		return
	}
	base := taskPtr + "/with/args"
	raw, present := with["args"]
	if !present || raw == nil {
		raw = map[string]any{} // 运行时省略 args 按 {} 调用
		base = taskPtr + "/with"
	}
	if s, ok := raw.(string); ok {
		if _, isExpr := workflowExpr(s); isExpr {
			return
		}
	}
	if _, ok := raw.(map[string]any); !ok {
		v.errorf(CodeCallArgs, d, base, "调用 %s 的 args 必须是对象（键值对）", capID)
		return
	}
	v.checkArgsSchema(d, base, raw, capID, schema)
}

// checkArgsSchema 按能力的 inputSchema 检查一组参数（流程调用、仪表盘部件的 aggregate 等）；整值为 ${ … } 的位置跳过。
func (v *validator) checkArgsSchema(d *Document, base string, raw any, capID string, schema json.RawMessage) {
	if len(schema) == 0 {
		return
	}
	sch, err := CompileJSONSchema(schema)
	if err != nil {
		return // 能力定义本身无法编译：不是 DSL 作者的问题，由注册表报告
	}
	masked := map[string]bool{}
	val := maskExprs(raw, "", masked)
	verr := sch.Validate(val)
	if verr == nil {
		return
	}
	for _, le := range leafErrors(verr) {
		loc := pointerOf(le.InstanceLocation)
		if underMasked(loc, masked) {
			continue
		}
		msg := translate(le)
		if k, ok := le.ErrorKind.(*kind.AdditionalProperties); ok {
			msg = "能力 " + capID + " 没有参数 " + quoteList(k.Properties)
		}
		v.errorf(CodeCallArgs, d, base+loc, "调用 %s 的参数不符合能力定义：%s", capID, msg)
	}
}

// maskExprs 返回把整值为 ${ … } 的字符串换成 nil 的副本，并记下这些位置（相对 args 的 JSON Pointer）。
func maskExprs(x any, ptr string, masked map[string]bool) any {
	switch t := x.(type) {
	case string:
		if _, ok := workflowExpr(t); ok {
			masked[ptr] = true
			return nil
		}
		return t
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			out[k] = maskExprs(e, ptr+"/"+escapePtr(k), masked)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = maskExprs(e, ptr+"/"+strconv.Itoa(i), masked)
		}
		return out
	}
	return x
}

func underMasked(loc string, masked map[string]bool) bool {
	for p := loc; ; {
		if masked[p] {
			return true
		}
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			return false
		}
		p = p[:i]
	}
}

// ownInputSchemas 返回本应用能力的 inputSchema（Options.OwnCapabilities 按草稿生成；每次校验只生成一次）。
func (v *validator) ownInputSchemas() map[string]json.RawMessage {
	if v.ownInputs == nil {
		v.ownInputs = map[string]json.RawMessage{}
		if v.opts.OwnCapabilities != nil {
			for id, s := range v.opts.OwnCapabilities(v.app) {
				v.ownInputs[id] = s
			}
		}
	}
	return v.ownInputs
}
