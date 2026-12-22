// Package schematest 为迁移引擎各子包的测试提供 DSL 夹具与辅助函数（只在测试中使用）。
package schematest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// Key 是夹具中的应用 key。
const Key = "crm"

// ForKey 把夹具中的应用名 crm 换成 key（集成测试中每个测试一个应用）。
func ForKey(src, key string) string { return strings.ReplaceAll(src, "name: crm\n", "name: "+key+"\n") }

// 夹具中的稳定 ID。
const (
	AppID        = "app_01JF8Z6X3T8ZK4MNT9Q2W7E400"
	CustomerID   = "obj_01JF8Z6X3T8ZK4MNT9Q2W7E401"
	CustNameID   = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E402"
	CustLevelID  = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E403"
	CustPhoneID  = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E404"
	OppID        = "obj_01JF8Z6X3T8ZK4MNT9Q2W7E410"
	OppNameID    = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E411"
	OppCustID    = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E412"
	OppAmountID  = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E413"
	OppQtyID     = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E414"
	OppStageID   = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E419"
	OppIdxID     = "idx_01JF8Z6X3T8ZK4MNT9Q2W7E420"
	OppUniqIdxID = "idx_01JF8Z6X3T8ZK4MNT9Q2W7E421"
	RoleSalesID  = "rol_01JF8Z6X3T8ZK4MNT9Q2W7E430"
	// 汇总字段（CustomerRollups）。
	CustOppTotalID = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E405"
	CustOppCountID = "fld_01JF8Z6X3T8ZK4MNT9Q2W7E406"
)

// CustomerRollups 返回带反向关系 opportunities 与两个汇总字段的客户对象（与 Opportunity 一起使用）：
// opp_total = 赢单商机金额之和（filter: child.stage == 'won'），opp_count = 商机数。
func CustomerRollups() string {
	c := Replace(Customer, "  titleField: name\n", "  titleField: name\n  relations:\n    opportunities: {object: opportunity, field: customer}\n")
	return c + `      opp_total:
        type: string
        title: 赢单金额
        readOnly: true
        x-zeokeel-type: money
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E405
        x-zeokeel-rollup: {relation: opportunities, aggregate: sum, field: amount, filter: "child.stage == 'won'"}
      opp_count:
        type: integer
        title: 商机数
        readOnly: true
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E406
        x-zeokeel-rollup: {relation: opportunities, aggregate: count}
`
}

// Application 是应用资源。
const Application = `apiVersion: zeokeel.com/v1
kind: Application
metadata:
  name: crm
  id: app_01JF8Z6X3T8ZK4MNT9Q2W7E400
  title: 客户关系管理
spec:
  timezone: Asia/Shanghai
`

// Customer 是客户对象（两个字段）。
const Customer = `apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: customer
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E401
  title: 客户
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 客户名称, maxLength: 200, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E402}
      level:
        type: string
        title: 等级
        oneOf:
          - {const: A, title: 重点}
          - {const: B, title: 普通}
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E403
`

// Opportunity 是商机对象：引用客户、金额、带默认值的数量、枚举阶段、普通索引与唯一索引。
const Opportunity = `apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: opportunity
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E410
  title: 商机
spec:
  titleField: name
  schema:
    type: object
    required: [name, customer]
    properties:
      name: {type: string, title: 商机名称, maxLength: 200, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E411}
      customer:
        type: string
        format: uuid
        title: 客户
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E412
        x-zeokeel-ref: {object: customer}
      amount: {type: string, title: 预计金额, x-zeokeel-type: money, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E413}
      quantity: {type: integer, title: 数量, default: 1, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E414}
      stage: {type: string, title: 阶段, enum: [lead, won, lost], default: lead, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}
  indexes:
    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E420, fields: [customer, stage]}
    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E421, fields: [name], unique: true}
`

// RoleSales 是只能看自己记录的销售角色。
const RoleSales = `apiVersion: zeokeel.com/v1
kind: Role
metadata:
  name: sales
  id: rol_01JF8Z6X3T8ZK4MNT9Q2W7E430
  title: 销售
spec:
  permissions:
    - objects: [customer, opportunity]
      actions: [read, create, update]
      rows:
        - scope: owner
`

// Join 用 "---" 连接多个资源文本。
func Join(docs ...string) string {
	return strings.Join(docs, "---\n")
}

// Replace 替换一次 old；未命中时 panic（夹具写错）。
func Replace(src, old, new string) string {
	if !strings.Contains(src, old) {
		panic("schematest: 替换未命中: " + old)
	}
	return strings.Replace(src, old, new, 1)
}

// App 校验 DSL（完整功能集合）并返回类型化结果；有错误时测试失败。
func App(t testing.TB, src string) *dsl.App {
	t.Helper()
	return AppKey(t, src, Key)
}

// AppKey 同 App，应用 key 为 key（集成测试中每个测试一个应用）。
func AppKey(t testing.TB, src, key string) *dsl.App {
	t.Helper()
	r := dsl.ValidateSource([]byte(src), dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: key, Features: dsl.FeaturesAll})
	if !r.OK() {
		t.Fatalf("夹具 DSL 不合法:\n%s", r.Diagnostics.Errors().Error())
	}
	return r.App
}

// Content 返回 DSL 的规范化 content（dsl_version.content）。
func Content(t testing.TB, src string) json.RawMessage {
	t.Helper()
	docs, ds := dsl.Parse([]byte(src))
	if ds.HasErrors() {
		t.Fatal(ds.Error())
	}
	return dsl.Content(docs)
}

// Policies 是测试用的 PolicyCompiler：USING 为 owner_id = U（不区分角色），并记录调用。
type Policies struct {
	Calls []string
	Err   error
}

// RowPolicyUsing 实现 PolicyCompiler。
func (p *Policies) RowPolicyUsing(appKey string, content json.RawMessage, objectName string) (string, error) {
	p.Calls = append(p.Calls, fmt.Sprintf("%s/%s", appKey, objectName))
	if p.Err != nil {
		return "", p.Err
	}
	if !json.Valid(content) {
		return "", fmt.Errorf("content 不是合法 JSON")
	}
	return "owner_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid", nil
}

// RolePolicies 是随角色定义变化的 PolicyCompiler：DSL 中有 scope: owner 时为 "owner_id = U"，否则为 "true"。
type RolePolicies struct{}

// RowPolicyUsing 实现 PolicyCompiler。
func (RolePolicies) RowPolicyUsing(_ string, content json.RawMessage, _ string) (string, error) {
	if strings.Contains(string(content), `"scope":"owner"`) {
		return "owner_id = nullif(current_setting('zeokeel.user_id', true), '')::uuid", nil
	}
	return "true", nil
}

// RichApp 生成 n 组 "对象 + 表格视图 + 表单 + 定时流程" 的应用（每组约 2.5 KB），用于大应用规模预算。
func RichApp(n int) string {
	docs := []string{Application}
	for i := 0; i < n; i++ {
		var b strings.Builder
		fmt.Fprintf(&b, "apiVersion: zeokeel.com/v1\nkind: Object\nmetadata: {name: o%d, id: obj_01JF8Z6X3T8ZK4MNT9Q2W%05d, title: 对象%d}\n", i, i, i)
		b.WriteString("spec:\n  titleField: name\n  schema:\n    type: object\n    required: [name]\n    properties:\n")
		fmt.Fprintf(&b, "      name: {type: string, title: 名称, maxLength: 200, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q%05d00}\n", i)
		for f := 1; f < 10; f++ {
			fmt.Fprintf(&b, "      f%d: {type: integer, title: 字段%d, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q%05d%02d}\n", f, f, i, f)
		}
		if i > 0 {
			fmt.Fprintf(&b, "      parent: {type: string, format: uuid, title: 上级, x-zeokeel-ref: {object: o%d}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q%05d99}\n", i-1, i)
		}
		docs = append(docs, b.String())
		docs = append(docs, fmt.Sprintf(`apiVersion: zeokeel.com/v1
kind: View
metadata: {name: o%[1]d_table, title: 对象%[1]d}
spec:
  object: o%[1]d
  type: table
  table:
    columns: [name, f1, f2, f3, f4, f5]
    quickFilters: [f1]
  sort:
    - {field: created_at, dir: desc}
`, i))
		docs = append(docs, fmt.Sprintf(`apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: o%[1]d_default, title: 对象%[1]d表单}
spec:
  object: o%[1]d
  purpose: [create, edit]
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: "#/properties/name"}
      - {type: Control, scope: "#/properties/f1"}
      - {type: Control, scope: "#/properties/f2"}
`, i))
		docs = append(docs, fmt.Sprintf(`apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: o%[1]d_daily, title: 对象%[1]d日检}
spec:
  document: {dsl: '1.1.0', namespace: %[2]s, name: o%[1]d-daily, version: '1.0.0'}
  evaluate: {language: cel}
  schedule: {cron: '0 2 * * *'}
  do:
    - find:
        call: zeokeel:1.0.0@default
        with:
          capability: %[2]s.o%[1]d.query
          args:
            filter: {field: f1, op: gt, value: 0}
            fields: [id]
            limit: 100
`, i, Key))
	}
	return Join(docs...)
}
