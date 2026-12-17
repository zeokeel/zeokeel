import { describe, expect, it } from 'vitest'
import type { UiManifest } from './manifest.ts'
import { navEntries } from './navigation.ts'
import { siteBase } from './site.tsx'

const manifest: UiManifest = {
  objects: {
    customer: { title: '客户', schema: { type: 'object' } },
    opportunity: { title: '商机', schema: { type: 'object' } },
  },
  views: {
    pipeline: { title: '商机看板', spec: { object: 'opportunity', type: 'kanban' } },
    secret_view: { title: '无权视图', spec: { object: 'hidden_obj', type: 'table' } },
  },
}

describe('navEntries（Navigation → 侧边栏菜单，第 5.12 节）', () => {
  it('按 Navigation 生成链接；无读权限的对象与视图不显示；空分组不显示', () => {
    const items = navEntries('crm', {
      ...manifest,
      navigation: {
        items: [
          {
            title: '销售',
            icon: 'trophy',
            children: [{ view: 'pipeline' }, { object: 'customer' }, { object: 'hidden_obj' }, { view: 'secret_view' }],
          },
          { title: '空', children: [{ object: 'hidden_obj' }] },
          { title: '我的待办', builtin: 'my_tasks' },
          { builtin: 'notifications' },
        ],
      },
    })
    expect(items).toEqual([
      {
        key: 'g0',
        label: '销售',
        icon: 'trophy',
        children: [
          { key: 'view:pipeline', label: '商机看板', to: '/a/crm/views/pipeline', icon: 'project' },
          { key: 'object:customer', label: '客户', to: '/a/crm/objects/customer', icon: 'profile' },
        ],
      },
      {
        key: 'builtin:my_tasks',
        label: '我的待办',
        to: '/a/crm/approvals?tab=tasks',
        builtin: 'my_tasks',
        icon: 'check-square',
      },
      {
        key: 'builtin:notifications',
        label: undefined,
        to: '/a/crm/notifications',
        builtin: 'notifications',
        icon: 'bell',
      },
    ])
  })

  it('没有 Navigation 时列出全部可读对象', () => {
    expect(navEntries('crm', manifest)).toEqual([
      { key: 'object:customer', label: '客户', to: '/a/crm/objects/customer', icon: 'profile' },
      { key: 'object:opportunity', label: '商机', to: '/a/crm/objects/opportunity', icon: 'profile' },
    ])
  })

  it('菜单图标（ADR-136）：DSL 的 icon 优先；缺省时分组为文件夹，对象为列表，视图按类型，内置页按用途', () => {
    const m: UiManifest = {
      objects: { customer: { title: '客户', schema: { type: 'object' } } },
      views: {
        t: { title: '表', spec: { object: 'customer', type: 'table' } },
        k: { title: '看板', spec: { object: 'customer', type: 'kanban' } },
        c: { title: '日历', spec: { object: 'customer', type: 'calendar' } },
        d: { title: '报表', spec: { object: 'customer', type: 'dashboard' } },
        p: { title: '透视', spec: { object: 'customer', type: 'pivot' } },
        g: { title: '甘特', spec: { object: 'customer', type: 'gantt' } },
        r: { title: '树', spec: { object: 'customer', type: 'tree' } },
      },
      navigation: {
        items: [
          { title: '分组', children: [{ object: 'customer', icon: 'team' }] },
          ...['t', 'k', 'c', 'd', 'p', 'g', 'r'].map((view) => ({ view })),
          { builtin: 'my_approvals' as const },
        ],
      },
    }
    const icons = navEntries('crm', m).map((e) => e.icon)
    expect(icons).toEqual([
      'folder',
      'table',
      'project',
      'calendar',
      'dashboard',
      'pie-chart',
      'schedule',
      'apartment',
      'audit',
    ])
    expect(navEntries('crm', m)[0]?.children?.[0]?.icon).toBe('team')
  })

  it('应用 key、对象名做 URL 编码', () => {
    expect(navEntries('a b', { objects: { x: { schema: { type: 'object' } } } })[0]?.to).toBe('/a/a%20b/objects/x')
  })

  it('测试版站点使用 /t/<key> 前缀', () => {
    const items = navEntries(
      'crm',
      { ...manifest, navigation: { items: [{ object: 'customer' }, { builtin: 'my_tasks' }] } },
      '/t/crm',
    )
    expect(items.map((i) => i.to)).toEqual(['/t/crm/objects/customer', '/t/crm/approvals?tab=tasks'])
  })

  it('my_approvals 打开 "我的待办" 页的 "我发起的" 页签（与 my_tasks 不是同一入口）', () => {
    const items = navEntries('crm', { ...manifest, navigation: { items: [{ builtin: 'my_approvals' }] } })
    expect(items[0]?.to).toBe('/a/crm/approvals?tab=initiated')
  })
})

describe('siteBase', () => {
  it('正式版 /a/<key>，测试版 /t/<key>', () => {
    expect(siteBase('crm', 'prod')).toBe('/a/crm')
    expect(siteBase('crm', 'test')).toBe('/t/crm')
    expect(siteBase('a b', 'test')).toBe('/t/a%20b')
  })
})
