import { describe, expect, it } from 'vitest'
import { homeTarget } from './home.ts'
import type { UiManifest } from './manifest.ts'

const m: UiManifest = {
  objects: {
    customer: { title: '客户', schema: { type: 'object' } },
    deal: { title: '商机', schema: { type: 'object' } },
  },
  views: { pipeline: { title: '看板', spec: { object: 'deal', type: 'kanban' } } },
  navigation: { items: [{ title: '销售', children: [{ view: 'pipeline' }, { object: 'customer' }] }] },
}

describe('homeTarget（branding.home，第 12.12.2 节）', () => {
  it('auto：Navigation 第一项', () => {
    expect(homeTarget('crm', m, 'auto', '/a/crm')).toBe('/a/crm/views/pipeline')
    expect(homeTarget('crm', m, undefined, '/t/crm')).toBe('/t/crm/views/pipeline')
  })
  it('auto 且无 Navigation：第一个可读对象的列表', () => {
    expect(homeTarget('crm', { ...m, navigation: undefined }, 'auto', '/a/crm')).toBe('/a/crm/objects/customer')
  })
  it('todo：我的待办', () => {
    expect(homeTarget('crm', m, 'todo', '/a/crm')).toBe('/a/crm/approvals?tab=tasks')
  })
  it('视图名：该视图；视图不可读时退回 auto', () => {
    expect(homeTarget('crm', m, 'pipeline', '/a/crm')).toBe('/a/crm/views/pipeline')
    const noNav = { ...m, navigation: { items: [{ object: 'customer' }] } }
    expect(homeTarget('crm', noNav, 'pipeline', '/a/crm')).toBe('/a/crm/views/pipeline')
    expect(homeTarget('crm', noNav, 'hidden_view', '/a/crm')).toBe('/a/crm/objects/customer')
  })
  it('没有任何可读内容时为空', () => {
    expect(homeTarget('crm', { objects: {} }, 'auto', '/a/crm')).toBeUndefined()
  })
})
