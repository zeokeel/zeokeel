import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it, vi } from 'vitest'
import { savedViewActions } from './savedViewActions.ts'
import type { SavedView } from './savedViews.ts'

function fakeClient() {
  const calls: { cap: string; args: unknown; key?: string }[] = []
  const client = {
    call: vi.fn(async (cap: string, args?: Record<string, unknown>, opts?: { idempotencyKey?: string }) => {
      calls.push({ cap, args, ...(opts?.idempotencyKey ? { key: opts.idempotencyKey } : {}) })
      return { id: 'new' }
    }),
  } as unknown as ApiClient
  return { client, calls }
}

const view: SavedView = { id: 'v1', object: 'opp', baseView: 'pipe', name: '甲', spec: { sort: [] }, isDefault: false }

describe('savedViewActions', () => {
  it('另存为调用 <app>.view.save（新建，带幂等键），完成后刷新 manifest', async () => {
    const { client, calls } = fakeClient()
    const invalidate = vi.fn(async () => {})
    const a = savedViewActions({ client, app: 'crm', object: 'opp', baseView: 'pipe', invalidate })
    const id = await a.saveAs({ name: ' 新 ', spec: { pageSize: 20 }, isDefault: true })
    expect(id).toBe('new')
    expect(calls[0]?.cap).toBe('crm.view.save')
    expect(calls[0]?.args).toEqual({
      object: 'opp',
      baseView: 'pipe',
      name: '新',
      spec: { pageSize: 20 },
      isDefault: true,
    })
    expect(calls[0]?.key).toBeTruthy()
    expect(invalidate).toHaveBeenCalledTimes(1)
  })
  it('覆盖保存按 id 写入新的 spec，保留名称与默认标记', async () => {
    const { client, calls } = fakeClient()
    const a = savedViewActions({ client, app: 'crm', object: 'opp', invalidate: async () => {} })
    await a.overwrite(view, { columns: [] })
    expect(calls[0]?.args).toEqual({
      id: 'v1',
      object: 'opp',
      baseView: 'pipe',
      name: '甲',
      spec: { columns: [] },
      isDefault: false,
    })
  })
  it('设为默认 / 取消默认', async () => {
    const { client, calls } = fakeClient()
    const a = savedViewActions({ client, app: 'crm', object: 'opp', invalidate: async () => {} })
    await a.setDefault(view, true)
    expect(calls[0]?.args).toMatchObject({ id: 'v1', isDefault: true, spec: { sort: [] } })
  })
  it('删除调用 <app>.view.delete', async () => {
    const { client, calls } = fakeClient()
    const invalidate = vi.fn(async () => {})
    const a = savedViewActions({ client, app: 'crm', object: 'opp', invalidate })
    await a.remove('v1')
    expect(calls[0]).toMatchObject({ cap: 'crm.view.delete', args: { id: 'v1' } })
    expect(invalidate).toHaveBeenCalled()
  })
})
