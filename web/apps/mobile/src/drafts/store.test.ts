import { describe, expect, it } from 'vitest'
import { draftKey, memoryStore } from './store.ts'

describe('本机存储（IndexedDB 接口的内存实现）', () => {
  it('put / get / delete / list', async () => {
    const s = memoryStore()
    await s.put('drafts', { key: 'a', n: 1 })
    await s.put('drafts', { key: 'b', n: 2 })
    await s.put('queue', { key: 'a', n: 3 })
    expect(await s.get('drafts', 'a')).toEqual({ key: 'a', n: 1 })
    expect((await s.list('drafts')).length).toBe(2)
    await s.delete('drafts', 'a')
    expect(await s.get('drafts', 'a')).toBeUndefined()
    expect(await s.list('queue')).toEqual([{ key: 'a', n: 3 }])
  })
  it('存取的是副本：之后修改原对象不影响存储', async () => {
    const s = memoryStore()
    const v = { key: 'a', data: { x: 1 } }
    await s.put('drafts', v)
    v.data.x = 2
    expect(await s.get('drafts', 'a')).toEqual({ key: 'a', data: { x: 1 } })
  })
})

describe('草稿键 user/env/app/object/recordId|new（ADR-098）', () => {
  it('新建与编辑', () => {
    expect(draftKey({ user: 'u1', env: 'prod', app: 'crm', object: 'visit' })).toBe('u1/prod/crm/visit/new')
    expect(draftKey({ user: 'u1', env: 'test', app: 'crm', object: 'visit', recordId: 'r9' })).toBe(
      'u1/test/crm/visit/r9',
    )
  })
})
