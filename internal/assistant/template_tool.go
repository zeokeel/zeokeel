package assistant

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 构建助手内置的模板读取工具（参考 DSH/Anthropic 的工具设计：按需发现、控制结果体积、参数含义自解释）：
// 新应用轮次可按匹配模板读取完整对象/角色/审批/流程清单，避免只凭模板目录摘要漏掉核心对象；
// 默认不返回大的模板 DSL 原文，需要复用结构时显式 include_sources=true。

// ToolTemplateGet 是查看内置模板完整清单的内部工具。
const ToolTemplateGet = "template_get"

const templateGetDesc = "读取内置应用模板的完整清单：说明，以及模板包含的对象（名称、标题、字段数）、角色、审批、流程、视图、表单。" +
	"需求与某个模板场景相近时先用它，保留模板列出的全部核心对象与角色，再按需求增删；不要把核心数据对象合并成状态或流程。" +
	"默认只返回范围清单（较小）；需要参考模板的对象字段/角色/流程结构时设 include_sources: true 返回模板 DSL 原文（可能较长，只按需阅读，不要整段照抄）。"

const templateGetSchema = `{"type":"object","properties":{` +
	`"name":{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}$","description":"模板标识（来自模板目录摘要，如 visitor、expense）"},` +
	`"include_sources":{"type":"boolean","description":"是否同时返回模板 DSL 原文，默认 false（只返回对象/角色清单）"}},` +
	`"required":["name"],"additionalProperties":false}`

func (t *turn) templateGet(ctx context.Context, args json.RawMessage) (any, *contract.Error) {
	var in struct {
		Name           string `json:"name"`
		IncludeSources bool   `json:"include_sources"`
	}
	if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.Name) == "" {
		return nil, contract.Errorf(contract.CodeInvalidInput, "template_get 需要模板标识 name（如 visitor）")
	}
	raw, _ := json.Marshal(map[string]any{"name": strings.TrimSpace(in.Name)})
	res, err := t.s.opts.Invoker.Invoke(ctx, t.p, "platform.template.get", raw)
	if err != nil {
		ce := contract.AsError(err)
		if ce == nil {
			return nil, contract.Errorf(contract.CodeUnavailable, "读取模板失败：%v", err)
		}
		if ce.Hint == "" {
			ce.Hint = "从模板目录摘要里选择一个存在的模板标识（name）再调用 template_get"
		}
		return nil, ce
	}
	if res == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "模板服务未返回内容，请稍后重试")
	}
	var out map[string]any
	b, _ := json.Marshal(res.Value)
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{}
	}
	if src, ok := out["sources"].(string); ok {
		out["sourcesBytes"] = len(src)
		if !in.IncludeSources {
			delete(out, "sources")
		}
	}
	out["note"] = "按模板的核心对象与角色结构增删生成，不要漏掉模板对象，也不要用流程或状态替代数据对象；最终只提交你实际需要的资源。"
	return out, nil
}
