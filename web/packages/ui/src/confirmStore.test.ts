import { describe, expect, it } from 'vitest'
import { createConfirmStore } from './confirmStore.ts'

const guide = { confirmationId: 'c1', confirmUrl: '/confirm/c1', expiresAt: '2026-12-10T10:10:00Z' }

describe('确认对话框队列（428 → 打开确认对话框，第 12.3.4 节）', () => {
  it('request 打开对话框，resolve 返回结果并关闭', async () => {
    const store = createConfirmStore()
    const p = store.getState().request(guide, 'crm.x.delete')
    expect(store.getState().current).toEqual({ guide, capability: 'crm.x.delete' })
    store.getState().resolve({ status: 'executed', result: 1 })
    await expect(p).resolves.toEqual({ status: 'executed', result: 1 })
    expect(store.getState().current).toBeUndefined()
  })

  it('多个请求依次显示', async () => {
    const store = createConfirmStore()
    const p1 = store.getState().request(guide, 'a.b.c')
    const p2 = store.getState().request({ ...guide, confirmationId: 'c2' }, 'a.b.d')
    expect(store.getState().current?.guide.confirmationId).toBe('c1')
    store.getState().resolve({ status: 'rejected' })
    await expect(p1).resolves.toEqual({ status: 'rejected' })
    expect(store.getState().current?.guide.confirmationId).toBe('c2')
    store.getState().resolve({ status: 'cancelled' })
    await expect(p2).resolves.toEqual({ status: 'cancelled' })
    expect(store.getState().current).toBeUndefined()
  })

  it('没有打开的对话框时 resolve 无效果', () => {
    const store = createConfirmStore()
    expect(() => store.getState().resolve({ status: 'cancelled' })).not.toThrow()
  })
})
