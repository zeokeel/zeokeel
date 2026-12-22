package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/store"
)

// actionRunner 执行 Action 的执行体（workflow.Engine.RunAction）。
type actionRunner func(ctx context.Context, app, action string, call *contract.Call) (*contract.Result, error)

// actionSpecs 为 DSL 中的 Action 生成能力（第 5.9.1 节）：对象级 <app>.<object>.<动作名>，应用级 <app>.<动作名>。
// 无法通过注册表校验的动作被丢弃并经 onInvalid 报告，不影响应用的其他能力。
func actionSpecs(a *dsl.App, run actionRunner, onInvalid func(id string, err error)) []contract.CapabilitySpec {
	var out []contract.CapabilitySpec
	for _, ac := range a.Actions {
		s, err := actionSpec(a, ac, run)
		if err == nil {
			err = registry.Check(s) // 与 Build 规则相同，按定义内容缓存
		}
		if err != nil {
			if onInvalid != nil {
				onInvalid(s.ID, err)
			}
			continue
		}
		out = append(out, s)
	}
	return out
}

func actionSpec(a *dsl.App, ac *dsl.Action, run actionRunner) (contract.CapabilitySpec, error) {
	name := ac.Metadata.Name
	sp := ac.Spec
	s := contract.CapabilitySpec{
		ID: a.Key + "." + name, Scope: contract.ScopeApp, App: a.Key, Kind: contract.Kind(sp.Kind), Verb: contract.VerbAction,
		Title: ac.Metadata.Title, Description: ac.Metadata.Description, Source: contract.SourceDSL,
		Expose: contract.Exposure{MCP: true, UI: true}, Audit: contract.AuditMutation,
	}
	tier := dsl.TierExtended
	if sp.Object != "" {
		s.ID = a.Key + "." + sp.Object + "." + name
		if o := a.Object(sp.Object); o != nil {
			tier = o.Spec.ObjectTier()
		}
	} else if sp.MCP != nil && sp.MCP.Tier != "" {
		tier = sp.MCP.Tier
	}
	s.Tier = contract.Tier(tier)
	if s.Tier == contract.TierHidden {
		s.Expose.MCP = false
	}
	if s.Description == "" {
		s.Description = s.Title
	}
	if s.Kind == contract.KindQuery {
		s.Audit = contract.AuditNone
	} else {
		s.Idempotent = true
		destructive := sp.Destructive == nil || *sp.Destructive
		s.Annotations = contract.Annotations{Destructive: destructive}
	}
	switch sp.Risk {
	case "", dsl.RiskLow:
		s.Risk = contract.RiskLow
	case dsl.RiskMedium:
		s.Risk = contract.RiskMedium
	case dsl.RiskHigh:
		s.Risk = contract.RiskHigh
	case dsl.RiskCritical:
		s.Risk = contract.RiskCritical
	}
	switch sp.Confirm {
	case "human":
		s.Confirm = contract.ConfirmHuman
	case "approval":
		s.Confirm = contract.ConfirmApproval
	default:
		s.Confirm = contract.ConfirmNone
	}
	in, err := dsl.ActionInputSchema(ac)
	if err != nil {
		return s, fmt.Errorf("动作 %s 的 inputSchema: %w", name, err)
	}
	s.Input = in.JSON
	s.Output = json.RawMessage(`{"type":"object"}`)
	if sp.Output != nil {
		if s.Output, err = json.Marshal(sp.Output); err != nil {
			return s, err
		}
	}
	if s.Confirm == contract.ConfirmApproval {
		// 审批型能力的直接输出是 {"status":"pending_approval", ...}（第 10.6.4 节）。
		s.Output = json.RawMessage(`{"type":"object"}`)
	}
	ex, err := exampleFor(in.JSON)
	if err != nil {
		return s, err
	}
	s.Examples = []contract.Example{{Title: s.Title, Input: ex}}
	s.Handler = func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		if run == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "流程引擎未启用")
		}
		return run(ctx, store.AppRef(a.Key, callEnv(call)), name, call) // 按调用者环境执行（第 6.20.3 节）
	}
	return s, nil
}

// exampleFor 按 inputSchema 生成只含必填参数的示例输入（可选参数省略）。
func exampleFor(schema json.RawMessage) (json.RawMessage, error) {
	var doc map[string]any
	if err := json.Unmarshal(schema, &doc); err != nil {
		return nil, err
	}
	props, _ := doc["properties"].(map[string]any)
	req, _ := doc["required"].([]any)
	out := map[string]any{}
	for _, r := range req {
		n, _ := r.(string)
		p, _ := props[n].(map[string]any)
		if v, ok := paramExample(p); ok {
			out[n] = v
		}
	}
	return json.Marshal(out)
}

// paramExample 返回参数的示例值：给出 examples 时取第一个；带 pattern 时按 pattern 确定地生成
// （无法生成时返回 false，DSL 校验第 5 步已对必填参数报错）；否则按类型取值。
func paramExample(p map[string]any) (any, bool) {
	if ex, _ := p["examples"].([]any); len(ex) > 0 {
		return ex[0], true
	}
	if pat, _ := p["pattern"].(string); pat != "" {
		num := func(k string) int { f, _ := p[k].(float64); return int(f) }
		return jsonfmt.PatternExample(pat, num("minLength"), num("maxLength"))
	}
	if items, ok := p["items"].(map[string]any); ok && p["type"] == "array" {
		return arrayExample(p, items)
	}
	return exampleValue(p), true
}

// arrayExample 按 items 生成数组示例：元素个数取 minItems（至少 1 个，不超过 maxItems）；
// 元素无法生成（如 items 的 pattern 生成失败）时返回 false，不放 null 元素。
func arrayExample(p, items map[string]any) (any, bool) {
	n := 1
	if f, ok := p["minItems"].(float64); ok && int(f) > n {
		n = int(f)
	}
	if f, ok := p["maxItems"].(float64); ok && int(f) < n {
		n = int(f)
	}
	arr := make([]any, n)
	for i := range arr {
		v, ok := paramExample(items)
		if !ok {
			return nil, false
		}
		arr[i] = v
	}
	return arr, true
}

func exampleValue(p map[string]any) any {
	if e, ok := p["enum"].([]any); ok && len(e) > 0 {
		return e[0]
	}
	if o, ok := p["oneOf"].([]any); ok && len(o) > 0 {
		if m, ok := o[0].(map[string]any); ok {
			return m["const"]
		}
	}
	num := func(k string) float64 {
		f, _ := p[k].(float64)
		return f
	}
	switch p["type"] {
	case "integer", "number":
		return num("minimum")
	case "boolean":
		return false
	case "array":
		return []any{} // 有 items 时由 arrayExample 生成
	case "object":
		// 只含必填属性（与 exampleFor 相同）；数组元素是对象时也能通过 inputSchema
		props, _ := p["properties"].(map[string]any)
		req, _ := p["required"].([]any)
		out := map[string]any{}
		for _, r := range req {
			n, _ := r.(string)
			sp, _ := props[n].(map[string]any)
			if v, ok := paramExample(sp); ok {
				out[n] = v
			}
		}
		return out
	}
	switch p["format"] {
	case "uuid":
		return "01900000-0000-7000-8000-000000000001"
	case "date":
		return "2026-01-01"
	case "date-time":
		return "2026-01-01T00:00:00Z"
	case "time":
		return "09:00:00"
	case "email":
		return "user@example.com"
	case "uri":
		return "https://example.com"
	}
	return strings.Repeat("示", max(int(num("minLength")), 1))
}

// callEnv 返回调用者的环境（没有 Principal 时为正式版）。
func callEnv(c *contract.Call) contract.Env {
	if c == nil || c.Principal == nil {
		return contract.EnvProd
	}
	return c.Principal.Env
}
