import { describe, expect, it } from 'vitest'
import { layered, relationEdgeLabel, relationGraph } from './relations.ts'
import { listResources } from './source.ts'

const SRC = `kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema:
    properties:
      name: {type: string, title: 名称}
      owner: {type: string, format: uuid, x-zeokeel-type: user, title: 负责人}
  relations:
    opportunities: {object: opportunity, field: customer, title: 商机}
---
kind: Object
metadata: {name: opportunity, title: 商机}
spec:
  titleField: name
  schema:
    properties:
      name: {type: string, title: 名称}
      customer: {type: string, format: uuid, title: 客户, x-zeokeel-ref: {object: customer, onDelete: cascade}}
      tags: {type: array, x-zeokeel-type: multiref, items: {type: string, format: uuid}, x-zeokeel-ref: {object: tag}, title: 标签}
      ext: {type: string, format: uuid, title: 外部, x-zeokeel-ref: {object: account, app: erp}}
---
kind: View
metadata: {name: v, title: V}
spec: {object: customer, type: table}
`

describe('relationGraph（对象关系图：节点 = 对象，边 = ref / multiref 字段与反向关系）', () => {
  it('对象节点带字段数；引用了不存在的对象时生成虚节点', () => {
    const g = relationGraph(listResources(SRC))
    expect(g.nodes.map((n) => [n.id, n.title, n.missing ?? false])).toEqual([
      ['customer', '客户', false],
      ['opportunity', '商机', false],
      ['tag', 'tag', true],
      ['erp/account', 'erp/account', true],
    ])
    expect(g.nodes[0]?.fields).toBe(2)
  })

  it('ref、multiref 字段生成边，带 onDelete 与跨应用标记；反向关系只在找不到对应 ref 字段时单独成边', () => {
    const g = relationGraph(listResources(SRC))
    expect(g.edges).toEqual([
      {
        id: 'opportunity.customer',
        source: 'opportunity',
        target: 'customer',
        field: 'customer',
        kind: 'ref',
        label: '客户',
        onDelete: 'cascade',
        inverse: 'opportunities',
      },
      { id: 'opportunity.tags', source: 'opportunity', target: 'tag', field: 'tags', kind: 'multiref', label: '标签' },
      {
        id: 'opportunity.ext',
        source: 'opportunity',
        target: 'erp/account',
        field: 'ext',
        kind: 'ref',
        label: '外部',
        crossApp: true,
      },
    ])
  })

  it('反向关系引用的字段不存在时单独成边（标记为 broken）', () => {
    const src = `kind: Object
metadata: {name: a, title: A}
spec:
  titleField: x
  schema: {properties: {x: {type: string, title: X}}}
  relations:
    bs: {object: b, field: a}
---
kind: Object
metadata: {name: b, title: B}
spec:
  titleField: y
  schema: {properties: {y: {type: string, title: Y}}}
`
    const g = relationGraph(listResources(src))
    expect(g.edges).toEqual([
      { id: 'a.relations.bs', source: 'b', target: 'a', field: 'a', kind: 'relation', label: 'bs', broken: true },
    ])
  })
})

describe('layered（分层布局）', () => {
  it('按最长路径分层，同层纵向排列', () => {
    const pos = layered(
      ['a', 'b', 'c', 'd'],
      [
        ['a', 'b'],
        ['b', 'c'],
        ['a', 'd'],
      ],
    )
    expect(pos.a).toEqual({ x: 0, y: 0 })
    expect(pos.b?.x).toBe(pos.d?.x)
    expect(pos.c?.x).toBeGreaterThan(pos.b?.x ?? 0)
    expect(pos.b?.y).not.toBe(pos.d?.y)
  })

  it('跨层连线不穿过中间层的节点：相邻层上下错开半个行距', () => {
    // 客户 ← 联系人 ← 商机 ← 合同；跟进记录同时引用客户、联系人、商机
    const pos = layered(
      ['customer', 'contact', 'opp', 'contract', 'followup'],
      [
        ['customer', 'contact'],
        ['customer', 'opp'],
        ['contact', 'opp'],
        ['opp', 'contract'],
        ['customer', 'followup'],
        ['contact', 'followup'],
        ['opp', 'followup'],
      ],
      undefined,
      { balanced: true },
    )
    // 客户 → 商机（跨过联系人所在层）的水平线不经过联系人节点：两层纵向错开至少半个行距
    expect(Math.abs((pos.contact?.y ?? 0) - (pos.customer?.y ?? 0))).toBeGreaterThanOrEqual(60)
    expect(Math.abs((pos.contact?.y ?? 0) - (pos.opp?.y ?? 0))).toBeGreaterThanOrEqual(60)
    // 同层节点纵向间隔一个行距
    expect(Math.abs((pos.contract?.y ?? 0) - (pos.followup?.y ?? 0))).toBe(120)
  })

  it('有环时不死循环', () => {
    const pos = layered(
      ['a', 'b'],
      [
        ['a', 'b'],
        ['b', 'a'],
      ],
    )
    expect(Object.keys(pos)).toEqual(['a', 'b'])
  })
})

describe('relationEdgeLabel：删除规则用业务语言', () => {
  const names: Record<string, string> = {
    'designer.relations.onDelete.restrict': '删除时阻止',
    'designer.relations.onDelete.cascade': '级联删除',
  }
  const t = (k: string, o?: { defaultValue?: string }) => names[k] ?? o?.defaultValue ?? k
  it('restrict / cascade 显示中文，不显示英文原值', () => {
    expect(relationEdgeLabel({ label: '客户', kind: 'ref', onDelete: 'restrict' }, t)).toBe('客户（删除时阻止）')
    expect(relationEdgeLabel({ label: '明细', kind: 'multiref', onDelete: 'cascade' }, t)).toBe('明细 [*]（级联删除）')
    expect(relationEdgeLabel({ label: '负责人', kind: 'ref' }, t)).toBe('负责人')
    expect(relationEdgeLabel({ label: 'x', kind: 'ref', onDelete: 'other' }, t)).toBe('x（other）')
  })
})
