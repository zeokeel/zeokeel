package federation

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// toolRow 是 fed_tool 中可生成能力的一行（已批准的定义）。
type toolRow struct {
	ServerID     uuid.UUID
	Name         string
	Key          string
	Approved     ToolDef
	ApprovedHash string
}

// buildSpec 由已批准的定义生成 Source = federated 的平台能力（规格第 10.14.3 节）。
func buildSpec(srv serverRef, t toolRow, h func(ctx context.Context, c *contract.Call) (*contract.Result, error)) contract.CapabilitySpec {
	d := t.Approved
	kind := d.Kind()
	risk := d.Risk()
	confirm := contract.ConfirmNone
	if risk >= contract.RiskHigh {
		confirm = contract.ConfirmHuman
	}
	title := d.Title
	if title == "" {
		title = d.Name
	}
	desc, _ := truncateRunes("[外部服务 "+srv.Title+"] "+d.Description, maxDescRunes)
	s := contract.CapabilitySpec{
		ID: CapabilityID(srv.Prefix, t.Key), Scope: contract.ScopePlatform, Kind: kind, Verb: contract.VerbOther,
		Title: title, Description: desc,
		Input: inputSchemaFor(d, kind), Output: json.RawMessage(outputSchema),
		Examples: []contract.Example{{Title: "调用 " + title, Input: exampleInput(d.InputSchema)}},
		Risk:     risk, Confirm: confirm,
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceFederated,
		DryRun:  egressDryRun(srv, d), // 确认卡显示 "会发送数据到 <主机>"（ADR-476）
		Handler: h,
	}
	if kind == contract.KindQuery {
		s.Scopes = []string{"platform:read"}
		s.Annotations = contract.Annotations{ReadOnly: true, Idempotent: true}
	} else {
		s.Scopes = []string{"platform:write"}
		s.Idempotent = true
		s.Annotations = contract.Annotations{Destructive: risk >= contract.RiskHigh, OpenWorld: true}
	}
	return s
}

// exampleInput 按 Schema 的必填属性生成最小示例（字符串为空串、数字为 0 等；对象递归）。
func exampleInput(schema json.RawMessage) json.RawMessage {
	var top map[string]any
	if err := json.Unmarshal(schema, &top); err != nil {
		return json.RawMessage(`{}`)
	}
	b, _ := json.Marshal(exampleObject(top, 0))
	return b
}

func exampleObject(sch map[string]any, depth int) map[string]any {
	ex := map[string]any{}
	props, _ := sch["properties"].(map[string]any)
	req, _ := sch["required"].([]any)
	for _, r := range req {
		name, _ := r.(string)
		p, ok := props[name].(map[string]any)
		if !ok {
			continue
		}
		typ, _ := p["type"].(string)
		if arr, ok := p["type"].([]any); ok && len(arr) > 0 {
			typ, _ = arr[0].(string)
		}
		switch typ {
		case "string":
			ex[name] = ""
		case "integer", "number":
			ex[name] = 0
		case "boolean":
			ex[name] = false
		case "array":
			ex[name] = []any{}
		case "object":
			if depth < 8 {
				ex[name] = exampleObject(p, depth+1)
			} else {
				ex[name] = map[string]any{}
			}
		case "null":
			ex[name] = nil
		}
	}
	return ex
}
