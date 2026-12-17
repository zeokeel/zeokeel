import { type ApiClient, ApiError } from '@zeokeel/api-client'
import { describe, expect, it, vi } from 'vitest'
import { loadManifest, loadObjectPage, loadRecord } from './loaders.ts'
import type { UiManifest } from './manifest.ts'

const manifest: UiManifest = {
  objects: {
    opportunity: {
      title: '商机',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称' },
          customer: { type: 'string', format: 'uuid', title: '客户', 'x-zeokeel-ref': { object: 'customer' } },
          secret: { type: 'string', title: 'x', 'x-zeokeel-access': 'none' },
        },
      },
    },
  },
}

function fakeClient(result: unknown): { client: ApiClient; call: ReturnType<typeof vi.fn> } {
  const call = vi.fn(async () => result)
  const client = { call, capabilities: vi.fn(), auth: {} } as unknown as ApiClient
  return { client, call }
}

describe('loaders', () => {
  it('loadManifest 调用 <app>.ui.manifest', async () => {
    const { client, call } = fakeClient(manifest)
    expect(await loadManifest(client, 'crm')).toEqual(manifest)
    expect(call).toHaveBeenCalledWith('crm.ui.manifest', {}, {})
  })

  it('应用标识不合法（客户端 TypeError）按应用不存在（not_found）处理，不显示成网络错误', async () => {
    const client = {
      call: async () => {
        throw new TypeError('非法的能力 ID：does-not-exist.ui.manifest')
      },
    } as unknown as ApiClient
    const err = await loadManifest(client, 'does-not-exist').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).code).toBe('not_found')
  })
  it('loadManifest 拒绝缺少 objects 的响应', async () => {
    const { client } = fakeClient({})
    await expect(loadManifest(client, 'crm')).rejects.toThrow()
  })

  it('loadObjectPage 只请求列表列，并展开引用字段', async () => {
    const { client, call } = fakeClient({ items: [{ id: 'r1' }], hasMore: true, nextCursor: 'c2' })
    const res = await loadObjectPage(client, manifest, 'crm', 'opportunity', 'c1')
    expect(res).toEqual({ items: [{ id: 'r1' }], hasMore: true, nextCursor: 'c2' })
    expect(call).toHaveBeenCalledWith(
      'crm.opportunity.query',
      { fields: ['name', 'customer'], expand: ['customer'], limit: 50, cursor: 'c1' },
      {},
    )
  })

  it('未知对象报错', async () => {
    const { client } = fakeClient({})
    await expect(loadObjectPage(client, manifest, 'crm', 'nope')).rejects.toThrow()
  })

  it('loadRecord 调用 <app>.<obj>.get 并展开引用字段', async () => {
    const { client, call } = fakeClient({ id: 'r1', name: 'x' })
    expect(await loadRecord(client, manifest, 'crm', 'opportunity', 'r1')).toEqual({ id: 'r1', name: 'x' })
    expect(call).toHaveBeenCalledWith('crm.opportunity.get', { id: 'r1', expand: ['customer'] }, {})
  })

  it('loadRecord 同时展开组成明细（明细优先，最多 5 项）', async () => {
    const m: UiManifest = {
      objects: {
        ...manifest.objects,
        opportunity: {
          ...(manifest.objects.opportunity as UiManifest['objects'][string]),
          compositions: [
            { name: 'lines', object: 'line', fk: 'opp', minItems: 0, maxItems: 200, editable: true },
            { name: 'hidden', object: 'secret_line', fk: 'opp', minItems: 0, maxItems: 200, editable: true },
          ],
        },
        line: { schema: { type: 'object', properties: {} } },
      },
    }
    const { client, call } = fakeClient({ id: 'r1' })
    await loadRecord(client, m, 'crm', 'opportunity', 'r1')
    expect(call).toHaveBeenCalledWith('crm.opportunity.get', { id: 'r1', expand: ['lines', 'customer'] }, {})
  })
})
