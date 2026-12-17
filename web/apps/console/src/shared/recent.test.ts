import { describe, expect, it } from 'vitest'
import { recentHref, recentTitle } from './recent.ts'

describe('recentHref', () => {
  it('正式版 / 测试版、应用 / 对象 / 记录', () => {
    expect(recentHref({ app: 'crm', env: 'prod', title: 'x', at: '' })).toBe('/a/crm')
    expect(recentHref({ app: 'crm', env: 'test', object: 'deal', title: 'x', at: '' })).toBe('/t/crm/objects/deal')
    expect(recentHref({ app: 'crm', env: 'prod', object: 'deal', id: 'a/b', title: 'x', at: '' })).toBe(
      '/a/crm/objects/deal/a%2Fb',
    )
  })
})

describe('recentTitle：旧版本写入的 "对象名 记录 ID" 不显示 ID', () => {
  it('去掉末尾的记录 ID（UUID）', () => {
    const id = '01a26349-430e-7629-8343-91983366b875'
    expect(recentTitle({ app: 'crm', env: 'prod', object: 'deal', id, title: `商机 ${id}`, at: '' })).toBe('商机')
    expect(recentTitle({ app: 'crm', env: 'prod', object: 'deal', id: '42', title: '商机 42', at: '' })).toBe('商机')
    expect(recentTitle({ app: 'crm', env: 'prod', object: 'deal', id, title: '商机 · 华东续约', at: '' })).toBe(
      '商机 · 华东续约',
    )
    expect(recentTitle({ app: 'crm', env: 'prod', title: '销售管理', at: '' })).toBe('销售管理')
  })
})
