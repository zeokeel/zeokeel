package uimanifest

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

const inputSchema = `{
  "type": "object",
  "properties": {
    "ifNoneMatch": {"type": "string", "maxLength": 200, "description": "上次返回的 etag；与当前 ETag 相同时只返回 {etag, notModified: true}"}
  },
  "additionalProperties": false
}`

const outputSchema = `{
  "type": "object",
  "required": ["etag"],
  "properties": {
    "etag": {"type": "string", "description": "由快照号、用户角色集合、部门与保存的视图计算；任一变化即改变"},
    "notModified": {"type": "boolean"},
    "snapshot": {"type": "integer"},
    "timeZone": {"type": "string"},
    "user": {"type": "object"},
    "objects": {"type": "object", "description": "可读对象：{id, title, titleField, schema（字段带 x-zeokeel-access: read|write|none）, stateMachine?, relations?, compositions?（组成明细：{name, object, fk, title, minItems, maxItems, editable, editableWhen?, orderBy?}）, history}"},
    "objectIds": {"type": "object", "additionalProperties": {"type": "string"}, "description": "对象稳定 ID → api_name"},
    "navigation": {"type": "object"},
    "views": {"type": "object"},
    "forms": {"type": "object"},
    "actions": {"type": "object", "description": "当前用户可执行的动作（Action）：{id, title, titles?, description?, object?（省略为应用级）, kind（query|mutation|conversion）, input?, output?, risk, confirm, confirmText?, bulk；单据转换另有 to, when?, lines?}"},
    "savedViews": {"type": "array", "items": {"type": "object"}},
    "app": {
      "type": "object",
      "required": ["key", "title", "branding", "env", "launched"],
      "description": "应用站点外壳信息（v2）：branding 已填入默认值；env 为调用环境；launched 为应用是否已上线；actAs 为测试版中的角色视角",
      "properties": {
        "key": {"type": "string"},
        "title": {"type": "string"},
        "titles": {"type": "object", "additionalProperties": {"type": "string"}},
        "defaultLocale": {"type": "string"},
        "description": {"type": "string"},
        "icon": {"type": "string"},
        "branding": {"type": "object", "required": ["title", "primaryColor", "navLayout", "home", "density"]},
        "env": {"enum": ["prod", "test"]},
        "launched": {"type": "boolean"},
        "actAs": {"type": "string"}
      }
    }
  }
}`

// Spec 返回应用 a（快照号 snapshotNo）的 <app>.ui.manifest：query、Tier extended、MCP 与界面均暴露
// （第 10.4.2 节、第 12.3.1 节）。能力级授权（在应用中有任一有效角色，第 8.11 节）由 registry 第 ⑤ 步完成；
// 内容按用户权限裁剪。handler 绑定快照 a。
func (s *Service) Spec(a *dsl.App, snapshotNo int64) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: a.Key + ".ui.manifest", Scope: contract.ScopeApp, App: a.Key, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: "界面元数据",
		Description: "返回应用界面的元数据：菜单（Navigation）、视图、表单、当前用户可读对象的 JSON Schema（字段带 x-zeokeel-access: read|write|none）、" +
			"对象稳定 ID 到名称的映射与当前用户保存的视图。用于了解应用有哪些对象、字段与页面。",
		Input: json.RawMessage(inputSchema), Output: json.RawMessage(outputSchema),
		Examples: []contract.Example{
			{Title: "读取界面元数据", Input: json.RawMessage(`{}`)},
			{Title: "按 ETag 检查是否变化", Input: json.RawMessage(`{"ifNoneMatch":"\"0123456789abcdef0123456789abcdef\""}`)},
		},
		Annotations: contract.Annotations{ReadOnly: true, Idempotent: true},
		Risk:        contract.RiskLow, Confirm: contract.ConfirmNone, RateClass: contract.RateRead,
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceDSL,
		Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			var in struct {
				IfNoneMatch string `json:"ifNoneMatch"`
			}
			if len(bytes.TrimSpace(c.Args)) > 0 {
				if err := json.Unmarshal(c.Args, &in); err != nil {
					return nil, contract.Errorf(contract.CodeInvalidInput, "参数无效: %v", err)
				}
			}
			m, err := s.Build(ctx, a, snapshotNo, c.Principal)
			if err != nil {
				return nil, err
			}
			if in.IfNoneMatch != "" && in.IfNoneMatch == m.ETag {
				return &contract.Result{Value: map[string]any{"etag": m.ETag, "notModified": true}}, nil
			}
			return &contract.Result{Value: m}, nil
		},
	}
}
