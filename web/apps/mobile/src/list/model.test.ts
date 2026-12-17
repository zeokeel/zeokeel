import type { UiManifest } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import {
  cardSpec,
  desktopChoiceHref,
  desktopHref,
  desktopOnly,
  filterFields,
  kanbanCountRequest,
  kanbanGroups,
  listRequest,
  mobileNav,
  recordTitle,
  siteTabs,
} from './model.ts'

const m: UiManifest = {
  objects: {
    deal: {
      title: '商机',
      titleField: 'name',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称' },
          amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money' },
          stage: { type: 'string', title: '阶段', oneOf: [{ const: 'new', title: '新建' }] },
          customer: { type: 'string', format: 'uuid', title: '客户', 'x-zeokeel-ref': { object: 'customer' } },
          won: { type: 'boolean', title: '赢单' },
          tags: {
            type: 'array',
            title: '标签',
            'x-zeokeel-type': 'multienum',
            items: { type: 'string', enum: ['a', 'b'] },
          },
          secret: { type: 'string', title: '密', 'x-zeokeel-access': 'none' },
          note: { type: 'string', title: '备注' },
        },
      },
      stateMachine: { field: 'stage', transitions: [] },
    },
    customer: { title: '客户', schema: { type: 'object', properties: { title: { type: 'string' } } } },
  },
  views: {
    big: {
      title: '大单',
      spec: {
        object: 'deal',
        type: 'table',
        table: { columns: ['amount', 'customer'], quickFilters: ['won'] },
        filter: { field: 'amount', op: 'gt', value: '1000' },
        sort: [{ field: 'amount', dir: 'desc' }],
      },
    },
    dash: { spec: { object: 'deal', type: 'dashboard' } },
    piv: { spec: { object: 'deal', type: 'pivot', pivot: { rows: ['stage'], metrics: [{ fn: 'count', as: 'n' }] } } },
    plan: { spec: { object: 'deal', type: 'gantt', gantt: { startField: 'start', endField: 'end' } } },
    org: { title: '组织', spec: { object: 'deal', type: 'tree', tree: { parentField: 'parent' } } },
  },
  navigation: { items: [{ view: 'big' }, { object: 'deal', title: '全部商机' }, { builtin: 'my_tasks' }] },
}

describe('cardSpec', () => {
  it('默认列表：标题字段 + 其余前几个可读字段，状态字段单独显示', () => {
    const c = cardSpec(m, 'deal')
    expect(c.titleField).toBe('name')
    expect(c.state?.name).toBe('stage')
    expect(c.fields.map((f) => f.name)).toEqual(['amount', 'customer', 'won'])
  })
  it('视图：使用视图的列', () => {
    const c = cardSpec(m, 'deal', m.views?.big)
    expect(c.fields.map((f) => f.name)).toEqual(['amount', 'customer'])
  })
  it('recordTitle：标题字段，缺失时回退到 ID', () => {
    expect(recordTitle(m, 'deal', { id: 'r1', name: 'A' })).toBe('A')
    expect(recordTitle(m, 'deal', { id: 'r1' })).toBe('r1')
    expect(recordTitle(m, 'customer', { id: 'c1' })).toBe('c1')
  })
})

describe('filterFields', () => {
  it('默认：可读的枚举、多选、布尔字段', () => {
    expect(filterFields(m, 'deal').map((f) => f.name)).toEqual(['stage', 'won', 'tags'])
  })
  it('视图配置了快捷筛选时只用它', () => {
    expect(filterFields(m, 'deal', m.views?.big).map((f) => f.name)).toEqual(['won'])
  })
})

describe('listRequest', () => {
  it('第一页：字段含 id、标题、卡片字段、状态；展开引用；limit 20', () => {
    const r = listRequest({ app: 'crm', m, object: 'deal' })
    expect(r.capability).toBe('crm.deal.query')
    expect(r.args).toEqual({
      fields: ['id', 'name', 'stage', 'amount', 'customer', 'won'],
      expand: ['customer'],
      limit: 20,
    })
  })
  it('搜索（标题字段 contains）、筛选、视图过滤与排序、游标', () => {
    const r = listRequest({
      app: 'crm',
      m,
      object: 'deal',
      view: m.views?.big,
      search: ' 大 ',
      filters: { won: true, stage: undefined },
      cursor: 'c2',
    })
    expect(r.args.filter).toEqual({
      and: [
        { field: 'amount', op: 'gt', value: '1000' },
        { field: 'won', op: 'eq', value: true },
        { field: 'name', op: 'contains', value: '大' },
      ],
    })
    expect(r.args.sort).toEqual([{ field: 'amount', dir: 'desc' }])
    expect(r.args.cursor).toBe('c2')
  })
  it('没有标题字段的对象不做搜索', () => {
    const r = listRequest({ app: 'crm', m, object: 'customer', search: 'x' })
    expect(r.args.filter).toBeUndefined()
  })
})

describe('desktopOnly', () => {
  it('仪表盘、透视表、甘特图只在电脑上查看；树形、表格在移动端显示', () => {
    expect(desktopOnly(m.views?.dash)).toBe(true)
    expect(desktopOnly(m.views?.piv)).toBe(true)
    expect(desktopOnly(m.views?.plan)).toBe(true)
    expect(desktopOnly(m.views?.org)).toBe(false)
    expect(desktopOnly(m.views?.big)).toBe(false)
    expect(desktopOnly(undefined)).toBe(false)
  })
  it('菜单中不列出只在电脑上查看的视图', () => {
    const nav = mobileNav('crm', { ...m, navigation: { items: [{ view: 'piv' }, { view: 'plan' }, { view: 'org' }] } })
    expect(nav.map((n) => n.key)).toEqual(['view:org'])
  })
})

describe('mobileNav', () => {
  it('Navigation 项映射到移动端路由；仪表盘视图不在移动端提供', () => {
    const nav = mobileNav('crm', {
      ...m,
      navigation: {
        items: [{ view: 'big' }, { view: 'dash' }, { object: 'deal', title: '全部商机' }, { builtin: 'my_tasks' }],
      },
    })
    expect(nav).toEqual([
      { key: 'view:big', label: '大单', to: '/a/crm/views/big' },
      { key: 'object:deal', label: '全部商机', to: '/a/crm/objects/deal' },
      { key: 'builtin:my_tasks', builtin: 'my_tasks', to: '/a/crm/todo' },
    ])
  })
  it('分组展开为平铺列表', () => {
    const nav = mobileNav('crm', { ...m, navigation: { items: [{ title: '组', children: [{ object: 'customer' }] }] } })
    expect(nav).toEqual([{ key: 'object:customer', label: '客户', to: '/a/crm/objects/customer', group: '组' }])
  })
})

describe('mobileNav 测试版', () => {
  it('测试版站点以 /t/<key> 为前缀', () => {
    const nav = mobileNav(
      'crm',
      { ...m, navigation: { items: [{ object: 'deal' }, { builtin: 'my_approvals' }] } },
      '/t/crm',
    )
    expect(nav.map((i) => i.to)).toEqual(['/t/crm/objects/deal', '/t/crm/todo?tab=initiated'])
  })
})

describe('siteTabs（移动端底部标签栏，第 12.6 节）', () => {
  it('首页、Navigation 前两项、待办、我的', () => {
    const tabs = siteTabs(
      'crm',
      { ...m, navigation: { items: [{ view: 'big' }, { object: 'deal' }, { object: 'customer' }] } },
      '/a/crm',
    )
    expect(tabs.map((x) => [x.kind, x.to])).toEqual([
      ['home', '/a/crm'],
      ['nav', '/a/crm/views/big'],
      ['nav', '/a/crm/objects/deal'],
      ['todo', '/a/crm/todo'],
      ['me', '/a/crm/me'],
    ])
  })
  it('Navigation 中的待办等内置项不重复占用标签', () => {
    const tabs = siteTabs(
      'crm',
      { ...m, navigation: { items: [{ builtin: 'my_tasks' }, { object: 'deal' }] } },
      '/t/crm',
    )
    expect(tabs.map((x) => x.to)).toEqual(['/t/crm', '/t/crm/objects/deal', '/t/crm/todo', '/t/crm/me'])
  })
})

describe('kanbanGroups（看板在移动端按分组字段分段显示）', () => {
  const km: UiManifest = {
    ...m,
    objects: {
      ...m.objects,
      deal: {
        ...(m.objects.deal as NonNullable<UiManifest['objects'][string]>),
        schema: {
          type: 'object',
          properties: {
            name: { type: 'string', title: '名称' },
            stage: {
              type: 'string',
              title: '阶段',
              oneOf: [
                { const: 'new', title: '新建' },
                { const: 'won', title: '赢单' },
              ],
            },
            level: {
              type: 'string',
              title: '级别',
              oneOf: [
                { const: 'a', title: 'A' },
                { const: 'b', title: 'B' },
              ],
            },
          },
        },
        stateMachine: { field: 'stage', transitions: [] },
      },
    },
    views: {
      board: { title: '看板', spec: { object: 'deal', type: 'kanban' } },
      byLevel: { title: '按级别', spec: { object: 'deal', type: 'kanban', kanban: { groupBy: 'level' } } },
      list: { spec: { object: 'deal', type: 'table' } },
    },
  }
  it('未指定 groupBy 时按状态机字段分组，按枚举顺序；状态字段不出现空分组', () => {
    const g = kanbanGroups(km, km.views?.board)
    expect(g?.field.name).toBe('stage')
    expect(g?.groups).toEqual([
      { value: 'new', title: '新建' },
      { value: 'won', title: '赢单' },
    ])
  })
  it('普通枚举字段多一个 "未分组"（值为空）', () => {
    const g = kanbanGroups(km, km.views?.byLevel)
    expect(g?.field.name).toBe('level')
    expect(g?.groups.map((x) => x.value)).toEqual(['a', 'b', null])
  })
  it('看板视图的卡片字段取 kanban.card', () => {
    const v = {
      spec: { object: 'deal', type: 'kanban' as const, kanban: { groupBy: 'level', card: ['name', 'level'] } },
    }
    expect(cardSpec(km, 'deal', v).fields.map((f) => f.name)).toEqual(['level'])
  })
  it('非看板视图返回 undefined', () => {
    expect(kanbanGroups(km, km.views?.list)).toBeUndefined()
    expect(kanbanGroups(km, undefined)).toBeUndefined()
  })
  it('分组的列表请求：在视图过滤上加分组条件（空分组为 is_null）', () => {
    const v = km.views?.byLevel
    const a = listRequest({ app: 'crm', m: km, object: 'deal', view: v, group: { field: 'level', value: 'a' } })
    expect(a.args.filter).toEqual({ field: 'level', op: 'eq', value: 'a' })
    const n = listRequest({ app: 'crm', m: km, object: 'deal', view: v, group: { field: 'level', value: null } })
    expect(n.args.filter).toEqual({ field: 'level', op: 'is_null' })
  })
  it('分组计数：<obj>.aggregate，按分组字段 count，带视图过滤与搜索', () => {
    const r = kanbanCountRequest({ app: 'crm', m: km, object: 'deal', view: km.views?.byLevel, search: 'x' })
    expect(r.capability).toBe('crm.deal.aggregate')
    expect(r.args).toEqual({
      groupBy: ['level'],
      metrics: [{ fn: 'count', as: 'n' }],
      filter: { field: 'name', op: 'contains', value: 'x' },
    })
  })
})

describe('desktopChoiceHref（手机上选择桌面版，第 12.12.5 节）', () => {
  it('追加 desktop=1，保留已有查询参数，不重复追加', () => {
    expect(desktopChoiceHref('/a/crm/views/dash')).toBe('/a/crm/views/dash?desktop=1')
    expect(desktopChoiceHref('/t/crm/views/dash?x=1')).toBe('/t/crm/views/dash?x=1&desktop=1')
    expect(desktopChoiceHref('/a/crm?desktop=1')).toBe('/a/crm?desktop=1')
    expect(desktopChoiceHref('/a/crm#h')).toBe('/a/crm?desktop=1#h')
  })
})

describe('desktopHref（移动端不提供的页面：打开桌面版）', () => {
  it('路由内路径即桌面站点路径（不带 /m 前缀），保留查询串', () => {
    expect(desktopHref('/a/crm/views/dash')).toBe('/a/crm/views/dash')
    expect(desktopHref('/t/crm/views/dash', '?x=1')).toBe('/t/crm/views/dash?x=1')
  })
})
