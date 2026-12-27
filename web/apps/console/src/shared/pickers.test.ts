import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it, vi } from 'vitest'
import { loadUserOptions } from './pickers.tsx'

function fakeClient(results: Record<string, unknown>) {
  const call = vi.fn(async (cap: string, _args?: unknown, _opts?: unknown) => results[cap])
  return { client: { call } as unknown as ApiClient, call }
}

const me = (departments: Array<{ id: string; isPrimary: boolean }>) =>
  departments.map((d) => ({ ...d, name: d.id, title: '' }))

describe('人员选择的候选项（第 12.2 节，issue #3）', () => {
  it('有关键词：platform.org.search', async () => {
    const { client, call } = fakeClient({
      'platform.org.search': { users: [{ id: 'u1', displayName: '张三', departments: [] }], departments: [] },
    })
    expect(await loadUserOptions(client, '张', [])).toEqual([{ value: 'u1', label: '张三' }])
    expect(call).toHaveBeenCalledWith('platform.org.search', { query: '张', limit: 20 }, expect.anything())
  })

  it('无关键词：先列本人主部门（含下级）成员，去重', async () => {
    const { client, call } = fakeClient({
      'platform.org.tree': {
        departments: [
          {
            id: 'd1',
            name: '销售部',
            depth: 0,
            members: [
              { id: 'u1', displayName: '张三' },
              { id: 'u2', displayName: '李四' },
            ],
          },
          { id: 'd2', name: '华东组', depth: 1, members: [{ id: 'u2', displayName: '李四' }] },
        ],
      },
    })
    const opts = await loadUserOptions(
      client,
      '',
      me([
        { id: 'd2', isPrimary: false },
        { id: 'd1', isPrimary: true },
      ]),
    )
    expect(opts).toEqual([
      { value: 'u1', label: '张三' },
      { value: 'u2', label: '李四' },
    ])
    expect(call).toHaveBeenCalledWith('platform.org.tree', { rootId: 'd1', includeMembers: true }, expect.anything())
  })

  it('无关键词且没有部门或部门没人：按姓名列前 20 位在职人员', async () => {
    const { client, call } = fakeClient({
      'platform.org.tree': { departments: [{ id: 'd1', name: '空部门', depth: 0, members: [] }] },
      'platform.org.search': { users: [{ id: 'u9', displayName: '赵六', departments: [] }], departments: [] },
    })
    expect(await loadUserOptions(client, '', [])).toEqual([{ value: 'u9', label: '赵六' }])
    expect(call).toHaveBeenCalledWith('platform.org.search', { query: '', limit: 20 }, expect.anything())
    call.mockClear()
    expect(await loadUserOptions(client, '', me([{ id: 'd1', isPrimary: true }]))).toEqual([
      { value: 'u9', label: '赵六' },
    ])
    expect(call).toHaveBeenCalledWith('platform.org.search', { query: '', limit: 20 }, expect.anything())
  })
})
