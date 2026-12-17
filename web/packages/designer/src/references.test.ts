// biome-ignore-all lint/suspicious/noTemplateCurlyInString: Open Workflow 运行时表达式 ${ … }
import { describe, expect, it } from 'vitest'
import { renameFieldEverywhere } from './references.ts'
import { listResources } from './source.ts'

const SRC = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: crm, title: CRM}
spec: {}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
      won_total:
        type: number
        x-zeokeel-rollup: {relation: deals, aggregate: sum, field: amount, filter: "child.amount > 0 && child.stage == 'won'"}
  relations:
    deals: {object: deal, field: customer, title: 商机}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: deal, title: 商机}
spec:
  titleField: name
  schema:
    type: object
    required: [amount]
    properties:
      name: {type: string, title: 名称}
      amount:   # 金额
        type: number
        x-zeokeel-validations:
          - {rule: "self >= 0", message: 非负}
      tax: {type: number, x-zeokeel-formula: "self.amount * 0.06"}
      customer: {type: string, format: uuid, x-zeokeel-ref: {object: customer}}
      owner_id: {type: string, format: uuid, x-zeokeel-type: user}
  x-zeokeel-validations:
    - {rule: "!has(self.amount) || self.amount < oldSelf.amount + 100", message: 太大}
  stateMachine:
    field: stage
    initial: lead
    transitions:
      - {name: win, from: [lead], to: won, requiredFields: [amount], guard: "self.amounts > 0 && self.amount > 0"}
---
apiVersion: paas.example.com/v1
kind: Form
metadata: {name: deal_form, title: 表单}
spec:
  object: deal
  uischema:
    type: VerticalLayout
    elements:
      - {type: Control, scope: "#/properties/amount"}
      - {type: Control, scope: "#/properties/amounts"}
      - type: Control
        scope: "#/properties/name"
        rule: {effect: SHOW, condition: {type: x-zeokeel-cel, expression: "self.amount > 10"}}
---
apiVersion: paas.example.com/v1
kind: Form
metadata: {name: customer_form, title: 客户表单}
spec:
  object: customer
  uischema: {type: VerticalLayout, elements: [{type: Control, scope: "#/properties/amount"}]}
---
apiVersion: paas.example.com/v1
kind: View
metadata: {name: deals, title: 列表}
spec:
  object: deal
  type: table
  table:
    columns: [name, {field: amount, width: 100}]
    quickFilters: [amount]
  kanban: {groupBy: stage, card: [name, amount]}
  filter: {and: [{field: amount, op: gt, value: 0}]}
  sort: [{field: amount, dir: desc}]
  dashboard:
    widgets:
      - {type: bar, title: 金额, aggregate: {groupBy: [stage], metrics: [{fn: sum, field: amount, as: total}]}}
---
apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: big_deal, title: 大额}
spec:
  object: deal
  steps:
    - {name: s1, title: 经理, when: "self.amount > 1000", assignees: [{managerOf: self.owner_id}, {field: owner_id}]}
---
apiVersion: paas.example.com/v1
kind: Role
metadata: {name: sales, title: 销售}
spec:
  permissions:
    - {objects: [deal], actions: [read], fields: {deny: [amount]}, rows: [{filter: "self.amount < 100"}]}
    - {objects: [deal, customer], actions: [read], fields: {readOnly: [amount]}, rows: [{filter: "self.amount < 5"}]}
    - {objects: ['*'], actions: [read], fields: {deny: [amount, name]}}
    - {objects: [customer], actions: [read], fields: {deny: [amount]}}
---
apiVersion: paas.example.com/v1
kind: Workflow
metadata: {name: on_deal, title: 流程}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: on-deal, version: '1.0.0'}
  schedule:
    on: {one: {with: {type: com.example.paas.record.created, subject: crm/deal, data: {record: {amount: 5}}}}}
  do:
    - upd:
        call: zeokeel:1.0.0@default
        with: {capability: crm.deal.update, args: {id: '\${ .record.id }', amount: 1}}
    - q:
        call: zeokeel:1.0.0@default
        with: {capability: crm.deal.query, args: {filter: {field: amount, op: gt, value: 1}}}
    - other:
        call: zeokeel:1.0.0@default
        with: {capability: crm.customer.update, args: {amount: 1}}
`

const res = (text: string, kind: string, name: string) =>
  listResources(text).find((r) => r.kind === kind && r.name === name)?.value as Record<string, never>
const at = (v: unknown, ...p: (string | number)[]) =>
  p.reduce<unknown>((o, k) => (o as Record<string, unknown>)?.[k], v)

describe('跨资源字段改名（deal.amount → total_amount）', () => {
  const out = renameFieldEverywhere(SRC, 'deal', 'amount', 'total_amount')

  it('对象自身：字段键、required、requiredFields、CEL 中的 self. / oldSelf.，保留注释', () => {
    const d = res(out, 'Object', 'deal')
    expect(Object.keys(at(d, 'spec', 'schema', 'properties') as object)).toContain('total_amount')
    expect(at(d, 'spec', 'schema', 'required')).toEqual(['total_amount'])
    expect(at(d, 'spec', 'schema', 'properties', 'tax', 'x-zeokeel-formula')).toBe('self.total_amount * 0.06')
    expect(at(d, 'spec', 'x-zeokeel-validations', 0, 'rule')).toBe(
      '!has(self.total_amount) || self.total_amount < oldSelf.total_amount + 100',
    )
    expect(at(d, 'spec', 'stateMachine', 'transitions', 0, 'requiredFields')).toEqual(['total_amount'])
    // 只替换完整标识符
    expect(at(d, 'spec', 'stateMachine', 'transitions', 0, 'guard')).toBe('self.amounts > 0 && self.total_amount > 0')
    expect(out).toContain('# 金额')
  })

  it('父对象的汇总：rollup.field 与 filter 中的 child.', () => {
    const r = at(res(out, 'Object', 'customer'), 'spec', 'schema', 'properties', 'won_total', 'x-zeokeel-rollup')
    expect(r).toMatchObject({ field: 'total_amount', filter: "child.total_amount > 0 && child.stage == 'won'" })
  })

  it('表单：scope 与 x-zeokeel-cel；其他对象的表单不变', () => {
    const els = at(res(out, 'Form', 'deal_form'), 'spec', 'uischema', 'elements') as Record<string, unknown>[]
    expect(els[0]?.scope).toBe('#/properties/total_amount')
    expect(els[1]?.scope).toBe('#/properties/amounts')
    expect(at(els[2], 'rule', 'condition', 'expression')).toBe('self.total_amount > 10')
    expect(at(res(out, 'Form', 'customer_form'), 'spec', 'uischema', 'elements', 0, 'scope')).toBe(
      '#/properties/amount',
    )
  })

  it('视图：列、快捷筛选、卡片、过滤、排序、仪表盘聚合', () => {
    const s = at(res(out, 'View', 'deals'), 'spec') as Record<string, never>
    expect(at(s, 'table', 'columns')).toEqual(['name', { field: 'total_amount', width: 100 }])
    expect(at(s, 'table', 'quickFilters')).toEqual(['total_amount'])
    expect(at(s, 'kanban', 'card')).toEqual(['name', 'total_amount'])
    expect(at(s, 'filter', 'and', 0, 'field')).toBe('total_amount')
    expect(at(s, 'sort', 0, 'field')).toBe('total_amount')
    expect(at(s, 'dashboard', 'widgets', 0, 'aggregate', 'metrics', 0)).toEqual({
      fn: 'sum',
      field: 'total_amount',
      as: 'total',
    })
  })

  it('审批：when 中的 self.；角色：只属于该对象的权限条目', () => {
    expect(at(res(out, 'Approval', 'big_deal'), 'spec', 'steps', 0, 'when')).toBe('self.total_amount > 1000')
    const ps = at(res(out, 'Role', 'sales'), 'spec', 'permissions') as never[]
    expect(at(ps[0], 'fields', 'deny')).toEqual(['total_amount'])
    expect(at(ps[0], 'rows', 0, 'filter')).toBe('self.total_amount < 100')
  })

  it('角色：多对象条目拆出该对象的副本（其余对象不变）；"*" 条目的字段列表追加新名', () => {
    const ps = at(res(out, 'Role', 'sales'), 'spec', 'permissions') as never[]
    expect(ps).toHaveLength(5)
    expect(ps[1]).toEqual({
      objects: ['customer'],
      actions: ['read'],
      fields: { readOnly: ['amount'] },
      rows: [{ filter: 'self.amount < 5' }],
    })
    expect(at(ps[2], 'fields', 'deny')).toEqual(['amount', 'name', 'total_amount'])
    expect(ps[3]).toEqual({ objects: ['customer'], actions: ['read'], fields: { deny: ['amount'] } })
    expect(ps[4]).toEqual({
      objects: ['deal'],
      actions: ['read'],
      fields: { readOnly: ['total_amount'] },
      rows: [{ filter: 'self.total_amount < 5' }],
    })
  })

  it('角色：不引用该字段的多对象条目不拆分', () => {
    const o2 = renameFieldEverywhere(SRC, 'deal', 'tax', 'vat')
    expect(at(res(o2, 'Role', 'sales'), 'spec', 'permissions')).toHaveLength(4)
  })

  it('流程：该对象的写入参数、查询过滤、事件数据匹配；其他对象的调用不变', () => {
    const w = res(out, 'Workflow', 'on_deal')
    expect(at(w, 'spec', 'schedule', 'on', 'one', 'with', 'data', 'record')).toEqual({ total_amount: 5 })
    expect(at(w, 'spec', 'do', 0, 'upd', 'with', 'args')).toEqual({ id: '${ .record.id }', total_amount: 1 })
    expect(at(w, 'spec', 'do', 1, 'q', 'with', 'args', 'filter', 'field')).toBe('total_amount')
    expect(at(w, 'spec', 'do', 2, 'other', 'with', 'args')).toEqual({ amount: 1 })
  })

  it('新名不合法或已存在时抛错，原文不变', () => {
    expect(() => renameFieldEverywhere(SRC, 'deal', 'amount', 'name')).toThrow()
    expect(() => renameFieldEverywhere(SRC, 'nope', 'amount', 'x')).toThrow()
    expect(renameFieldEverywhere(SRC, 'deal', 'amount', 'amount')).toBe(SRC)
  })
})
