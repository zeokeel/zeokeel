import { describe, expect, it } from 'vitest'
import { clearUserData, loadDraft, removeDraft, saveDraft } from './drafts.ts'
import { memoryStore } from './store.ts'

const at = new Date('2026-12-12T08:00:00Z')

describe('离线草稿', () => {
  it('保存、读取、删除', async () => {
    const s = memoryStore()
    await saveDraft(s, 'u1/prod/crm/visit/new', 'u1', { name: '甲' }, at)
    expect(await loadDraft(s, 'u1/prod/crm/visit/new')).toEqual({
      key: 'u1/prod/crm/visit/new',
      user: 'u1',
      data: { name: '甲' },
      blobs: [],
      savedAt: '2026-12-12T08:00:00.000Z',
    })
    await removeDraft(s, 'u1/prod/crm/visit/new')
    expect(await loadDraft(s, 'u1/prod/crm/visit/new')).toBeUndefined()
  })
  it('暂存的照片随草稿保存', async () => {
    const s = memoryStore()
    const blob = new Blob(['x'], { type: 'image/jpeg' })
    await saveDraft(s, 'k', 'u1', { photo: 'b1' }, at, [{ id: 'b1', field: 'photo', name: 'p.jpg', blob }])
    expect((await loadDraft(s, 'k'))?.blobs[0]?.id).toBe('b1')
  })
  it('登出时只清空本人的草稿与队列', async () => {
    const s = memoryStore()
    await saveDraft(s, 'u1/prod/a/o/new', 'u1', {}, at)
    await saveDraft(s, 'u2/prod/a/o/new', 'u2', {}, at)
    await s.put('queue', { key: 'q1', user: 'u1' })
    await s.put('queue', { key: 'q2', user: 'u2' })
    await clearUserData(s, 'u1')
    expect((await s.list('drafts')).map((d) => (d as { key: string }).key)).toEqual(['u2/prod/a/o/new'])
    expect((await s.list('queue')).map((d) => (d as { key: string }).key)).toEqual(['q2'])
  })
})
