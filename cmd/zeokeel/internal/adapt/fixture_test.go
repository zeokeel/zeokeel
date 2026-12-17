package adapt

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

const fixtureKey = "crm"

// fixtureSrc 是测试用 DSL：覆盖 M1 类型与部分 M2/M3 功能（以完整功能集合校验）。
const fixtureSrc = `apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: crm
  id: app_01JF8Z6X3T8ZK4MNT9Q2W7E400
  title: 客户关系管理
spec:
  timezone: Asia/Shanghai
---
apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: customer
  id: obj_01JF8Z6X3T8ZK4MNT9Q2W7E401
  title: 客户
  description: 客户档案
spec:
  titleField: name
  history: false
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
      deal_total:
        type: string
        title: 商机合计
        readOnly: true
        x-zeokeel-type: money
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E404
        x-zeokeel-rollup: {relation: opportunities, aggregate: sum, field: amount, filter: "child.won == true"}
  relations:
    opportunities: {object: opportunity, field: customer, title: 商机}
  mcp:
    tier: core
    descriptions: {query: 查询客户}
---
apiVersion: paas.example.com/v1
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
      name: {type: string, title: 商机名称, maxLength: 100, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E411}
      customer:
        type: string
        format: uuid
        title: 客户
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E412
        x-zeokeel-ref: {object: customer, onDelete: cascade}
      amount:
        type: string
        title: 预计金额
        x-zeokeel-type: money
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E413
        x-zeokeel-validations:
          - {rule: "self >= 0.0", message: 金额不能为负}
      rate: {type: string, title: 费率, x-zeokeel-type: decimal, x-zeokeel-precision: 10, x-zeokeel-scale: 4, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E414}
      quantity: {type: integer, title: 数量, default: 1, x-zeokeel-db: {notNull: true}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E415}
      stage: {type: string, title: 阶段, enum: [lead, quoting, won, lost], default: lead, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E416}
      close_date: {type: string, format: date, title: 预计成交, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E417}
      won: {type: boolean, title: 已赢单, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E418}
      reviewer: {type: string, format: uuid, title: 审核人, x-zeokeel-type: user, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E419}
      watchers:
        type: array
        title: 关注人
        maxItems: 5
        items: {type: string, format: uuid}
        x-zeokeel-type: multiuser
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E41A
      contacts:
        type: array
        title: 联系客户
        items: {type: string, format: uuid}
        x-zeokeel-type: multiref
        x-zeokeel-ref: {object: customer}
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E41B
      double:
        type: string
        title: 双倍金额
        readOnly: true
        x-zeokeel-type: money
        x-zeokeel-formula: "has(self.amount) ? self.amount * 2.0 : 0.0"
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E41C
      code:
        type: string
        title: 编号
        readOnly: true
        x-zeokeel-type: autonumber
        x-zeokeel-autonumber: {format: "OPP-{yyyy}-{seq:4}", reset: yearly}
        x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E41D
      secret: {type: string, title: 内部备注, x-zeokeel-sensitive: true, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E41E}
      note: {type: string, title: 备注, readOnly: true, x-zeokeel-type: longtext, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E41F}
      contract_file: {type: string, format: uuid, title: 合同, x-zeokeel-type: file, x-zeokeel-file: {maxSize: 20MiB, accept: [application/pdf]}, x-zeokeel-id: fld_01JF8Z6X3T8ZK4MNT9Q2W7E41G}
    x-zeokeel-validations:
      - {rule: "!has(self.quantity) || self.quantity > 0", message: 数量必须为正, fieldPath: .quantity, when: create}
  indexes:
    - {id: idx_01JF8Z6X3T8ZK4MNT9Q2W7E420, fields: [customer, stage]}
  search:
    fields: [name]
  capabilities:
    disabled: [export]
  stateMachine:
    field: stage
    initial: lead
    transitions:
      - name: quote
        id: trn_01JF8Z6X3T8ZK4MNT9Q2W7E421
        title: 报价
        from: [lead]
        to: quoting
        guard: "has(self.amount) && self.amount > 0.0"
        guardMessage: 需要金额
      - name: lose
        id: trn_01JF8Z6X3T8ZK4MNT9Q2W7E422
        title: 输单
        from: ["*"]
        to: lost
        roles: [sales]
        input:
          type: object
          properties:
            reason: {type: string, title: 原因}
---
apiVersion: paas.example.com/v1
kind: Script
metadata:
  name: pricing
  id: scr_01JF8Z6X3T8ZK4MNT9Q2W7E440
  title: 报价算法
spec:
  language: javascript
  source: |
    function main(ctx, input) { return {}; }
---
apiVersion: paas.example.com/v1
kind: Action
metadata:
  name: recalc
  id: act_01JF8Z6X3T8ZK4MNT9Q2W7E441
  title: 重算
spec:
  object: opportunity
  kind: mutation
  run: {script: pricing}
---
apiVersion: paas.example.com/v1
kind: Action
metadata:
  name: sync_all
  id: act_01JF8Z6X3T8ZK4MNT9Q2W7E442
  title: 全量同步
spec:
  kind: mutation
  run: {script: pricing}
---
apiVersion: paas.example.com/v1
kind: Role
metadata:
  name: sales
  id: rol_01JF8Z6X3T8ZK4MNT9Q2W7E430
  title: 销售
spec:
  permissions:
    - objects: [customer]
      actions: [read]
    - objects: [opportunity]
      actions: [read, create, update, lose]
      rows:
        - scope: owner
        - {scope: field, field: watchers}
        - filter: "self.stage == 'won' && self.reviewer == user.id"
      fields:
        deny: [secret]
        readOnly: [amount, rate]
    - objects: [opportunity]
      actions: [delete]
      rows:
        - scope: owner
      when: "self.stage == 'lead'"
  appActions: [sync_all]
---
apiVersion: paas.example.com/v1
kind: Role
metadata:
  name: manager
  id: rol_01JF8Z6X3T8ZK4MNT9Q2W7E431
  title: 经理
spec:
  permissions:
    - objects: ["*"]
      actions: ["*"]
      rows:
        - scope: department
  appActions: ["*"]
`

// fixtureApp 以完整功能集合校验夹具并返回类型化 DSL（注入 ExprChecker 时同时检查 CEL）。
func fixtureApp(t testing.TB, ec dsl.ExprChecker) *dsl.App {
	t.Helper()
	r := dsl.ValidateSource([]byte(fixtureSrc), dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: fixtureKey,
		Features: dsl.FeaturesAll, Expr: ec})
	if !r.OK() {
		t.Fatalf("夹具 DSL 不合法:\n%s", r.Diagnostics.Errors().Error())
	}
	return r.App
}

func TestFixtureValid(t *testing.T) {
	a := fixtureApp(t, nil)
	if len(a.Objects) != 2 || len(a.Roles) != 2 {
		t.Fatalf("对象 %d 角色 %d", len(a.Objects), len(a.Roles))
	}
}
