package search

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Result 是 <app>.search 的输出（MCP structuredContent 必须是对象，结果放在 results 中）。
type Result struct {
	Results []Hit `json:"results"`
}

var (
	searchInputSchema = json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "query": {"type": "string", "minLength": 1, "maxLength": %d, "description": "关键词；中文按词切分，多个词之间为 AND"},
    "objects": {"type": "array", "items": {"type": "string"}, "description": "可选：只在这些对象中检索（对象名）"},
    "limit": {"type": "integer", "minimum": 1, "maximum": %d, "description": "返回条数，默认 %d"}
  },
  "required": ["query"],
  "additionalProperties": false
}`, MaxQueryRunes, MaxLimit, DefaultLimit))
	searchOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "results": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "object": {"type": "string"},
          "id": {"type": "string", "format": "uuid"},
          "title": {"type": "string"},
          "snippet": {"type": "string", "description": "命中片段，命中词用【】标记"},
          "score": {"type": "number"}
        },
        "required": ["object", "id", "title", "snippet", "score"]
      }
    }
  },
  "required": ["results"]
}`)
)

// Spec 返回 <app>.search（第 10.4.2 节，P1；query、core；只在有对象声明 search.fields 时由调用方注册）。
// 能力级授权（应用中有任一有效角色）由 registry 第 ⑤ 步完成；结果按第 13.2.3 节过滤。
// app 为应用引用：能力 ID、App 与 scope 按应用 key，检索按引用在对应环境中进行（第 6.20.3 节）。
func (s *Service) Spec(app string) contract.CapabilitySpec {
	key, _ := store.SplitAppRef(app)
	return contract.CapabilitySpec{
		ID: key + ".search", Scope: contract.ScopeApp, App: key, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: "全文检索",
		Description: "在应用中按关键词全文检索记录（含附件中提取的文本），返回对象名、记录 ID、标题、命中片段与得分。" +
			"只检索当前用户可读的字段和可见的记录；需要完整数据时再用对象的 get 读取。",
		Input: searchInputSchema, Output: searchOutputSchema,
		Examples: []contract.Example{
			{Title: "检索合同", Input: json.RawMessage(`{"query":"服务器采购合同","limit":10}`)},
			{Title: "只在客户中检索", Input: json.RawMessage(`{"query":"华东","objects":["customer"]}`)},
		},
		Risk: contract.RiskLow, Confirm: contract.ConfirmNone, Scopes: []string{"app:" + key + ":read"},
		RateClass: contract.RateRead, Audit: contract.AuditReadAsync, Tier: contract.TierCore,
		Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			var q Query
			if err := json.Unmarshal(c.Args, &q); err != nil {
				return nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
			}
			hits, err := s.Search(ctx, app, c.Principal, q)
			if err != nil {
				return nil, err
			}
			return &contract.Result{Value: &Result{Results: hits}}, nil
		},
	}
}
