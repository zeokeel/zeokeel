import type { UiManifest } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { savedViewRows } from './rows.ts'

const m: UiManifest = {
  objects: {
    opp: { title: '商机', schema: { type: 'object' } },
    cust: { title: '客户', schema: { type: 'object' } },
  },
  views: { pipe: { title: '商机看板', spec: { object: 'opp', type: 'table' } } },
  savedViews: [
    { id: '1', object: 'opp', name: '乙', spec: {}, isDefault: false },
    { id: '2', object: 'opp', baseView: 'pipe', name: '甲', spec: {}, isDefault: true },
    { id: '3', object: 'cust', name: '丙', spec: {}, isDefault: false },
    { id: '4', object: 'gone', name: '丁', spec: {}, isDefault: false },
    { bad: true },
  ],
}

describe('savedViewRows', () => {
  it('列出当前用户的保存的视图：对象标题、所基于的视图标题、打开链接；按对象、名称排序', () => {
    const rows = savedViewRows('crm', m)
    expect(rows.map((r) => r.view.id)).toEqual(['3', '2', '1'])
    expect(rows[1]).toMatchObject({ objectTitle: '商机', baseViewTitle: '商机看板', link: '/a/crm/views/pipe' })
    expect(rows[2]?.link).toBe('/a/crm/objects/opp')
    expect(rows[2]?.baseViewTitle).toBeUndefined()
  })
  it('对象已不可访问的视图不列出；没有 savedViews 时为空', () => {
    expect(savedViewRows('crm', m).some((r) => r.view.id === '4')).toBe(false)
    expect(savedViewRows('crm', { objects: {} })).toEqual([])
  })
})
