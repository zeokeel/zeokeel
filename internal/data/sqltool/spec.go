package sqltool

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/contract"
)

var (
	inputSchema = json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "sql": {"type": "string", "minLength": 1, "maxLength": %d, "description": "一条只读 SQL 语句（PostgreSQL 19 方言），只能读取 BI 视图 app_<应用 key>_bi.<对象名>；参数用 $1、$2 … 引用"},
    "params": {"type": "array", "maxItems": %d, "items": {"type": ["string", "number", "boolean", "null"]}, "description": "按 $1…$n 绑定的参数"},
    "limit": {"type": "integer", "minimum": 1, "maximum": %d, "description": "最多返回的行数，默认 %d"}
  },
  "required": ["sql"],
  "additionalProperties": false
}`, MaxSQLLength, MaxParams, MaxLimit, DefaultLimit))
	outputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "columns": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {"name": {"type": "string"}, "type": {"type": "string", "description": "PG 类型名"}},
        "required": ["name", "type"]
      }
    },
    "rows": {"type": "array", "items": {"type": "array"}},
    "rowCount": {"type": "integer", "minimum": 0},
    "truncated": {"type": "boolean", "description": "为 true 表示还有更多行未返回"}
  },
  "required": ["columns", "rows", "rowCount", "truncated"]
}`)
)

// Spec 返回 <app>.sql.query（第 10.4.2、10.4.5 节）。只在应用开启 BI 视图（spec.bi.enabled）时由调用方注册。
// 只有应用 admin 可调用（第 8.11 节未列出的应用能力的默认规则，由 registry 第 ⑤ 步判定）。
func (s *Service) Spec(app string) contract.CapabilitySpec {
	bi := "app_" + app + "_bi"
	return contract.CapabilitySpec{
		ID: app + ".sql.query", Scope: contract.ScopeApp, App: app, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: "只读 SQL 查询",
		Description: "用一条只读 SQL 分析应用数据。只能读取 BI 视图 " + bi + ".<对象名>（每个对象一个视图，列名为字段名；" +
			"多值关联为 <对象名>__<字段名>），读不到其他表；敏感字段默认不在视图中。只读事务、语句超时 " +
			seconds(s.opts.StatementTimeout) + "，结果最多 " + fmt.Sprint(MaxLimit) + " 行。适合统计、分组、跨对象关联分析；" +
			"读取单条记录或需要按用户权限过滤时用对象的 query / get。",
		Input: inputSchema, Output: outputSchema,
		Examples: []contract.Example{
			{Title: "列出可查询的视图", Input: json.RawMessage(fmt.Sprintf(
				`{"sql":"SELECT table_name FROM information_schema.views WHERE table_schema = '%s' ORDER BY 1"}`, bi))},
			{Title: "带参数与行数上限", Input: json.RawMessage(`{"sql":"SELECT g AS n, g * $1::numeric AS amount FROM generate_series(1, 20) g","params":[1.5],"limit":10}`)},
		},
		Annotations: contract.Annotations{ReadOnly: true, Idempotent: true},
		Risk:        contract.RiskLow, Confirm: contract.ConfirmNone, Scopes: []string{"app:" + app + ":admin"},
		RateClass: contract.RateRead, Audit: contract.AuditReadAsync, Tier: contract.TierExtended,
		Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			var q Query
			if err := json.Unmarshal(c.Args, &q); err != nil {
				return nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
			}
			res, err := s.Query(ctx, app, q)
			if err != nil {
				return nil, err
			}
			return &contract.Result{Value: res}, nil
		},
	}
}
