import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it, vi } from 'vitest'
import type { UiManifest } from './manifest.ts'
import { createPickerSource } from './picker.ts'

function fakeClient(results: Record<string, unknown>) {
  const call = vi.fn(async (cap: string, _args?: unknown, _opts?: unknown) => results[cap])
  const upload = vi.fn(async () => {})
  return { client: { call, upload, capabilities: vi.fn(), auth: {} } as unknown as ApiClient, call, upload }
}

const manifest: UiManifest = {
  objects: { customer: { title: '客户', titleField: 'name', schema: { type: 'object' } } },
}

describe('createPickerSource（选择器的数据来源）', () => {
  it('人员搜索：platform.org.search({query})（任何登录用户可调用，不用只给管理员的 platform.user.list）', async () => {
    const { client, call } = fakeClient({
      'platform.org.search': { users: [{ id: 'u1', displayName: '张三', departments: [] }], departments: [] },
    })
    const s = createPickerSource(client, 'crm', manifest)
    expect(await s.search('user', '张')).toEqual([{ value: 'u1', label: '张三' }])
    expect(call).toHaveBeenCalledWith('platform.org.search', { query: '张', limit: 20 }, expect.anything())
    expect(call).not.toHaveBeenCalledWith('platform.user.list', expect.anything(), expect.anything())
  })

  it('人员搜索无关键词：先列本部门（含下级）成员，去重', async () => {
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
          {
            id: 'd2',
            name: '华东组',
            depth: 1,
            members: [
              { id: 'u2', displayName: '李四' },
              { id: 'u3', displayName: '王五' },
            ],
          },
        ],
      },
    })
    const m: UiManifest = {
      ...manifest,
      user: { id: 'u1', roles: [], departments: ['d2', 'd1'], primaryDepartment: 'd1' },
    }
    const s = createPickerSource(client, 'crm', m)
    expect(await s.search('user', '')).toEqual([
      { value: 'u1', label: '张三' },
      { value: 'u2', label: '李四' },
      { value: 'u3', label: '王五' },
    ])
    expect(call).toHaveBeenCalledWith('platform.org.tree', { rootId: 'd1', includeMembers: true }, expect.anything())
  })

  it('人员搜索无关键词且没有部门（或部门没人）：按姓名列出前 20 位在职人员', async () => {
    const { client, call } = fakeClient({
      'platform.org.search': { users: [{ id: 'u9', displayName: '赵六', departments: [] }], departments: [] },
    })
    const s = createPickerSource(client, 'crm', manifest)
    expect(await s.search('user', '')).toEqual([{ value: 'u9', label: '赵六' }])
    expect(call).toHaveBeenCalledWith('platform.org.search', { query: '', limit: 20 }, expect.anything())
  })

  it('部门搜索：platform.org.search；空关键字时用 org.tree', async () => {
    const { client, call } = fakeClient({
      'platform.org.search': { users: [], departments: [{ id: 'd1', name: '华东' }] },
      'platform.org.tree': { departments: [{ id: 'd2', name: '总部', depth: 0 }] },
    })
    const s = createPickerSource(client, 'crm', manifest)
    expect(await s.search('department', '华')).toEqual([{ value: 'd1', label: '华东' }])
    expect(await s.search('department', '')).toEqual([{ value: 'd2', label: '总部' }])
    expect(call).toHaveBeenCalledWith('platform.org.search', { query: '华', limit: 20 }, expect.anything())
  })

  it('记录搜索：目标对象的 query，按 titleField contains', async () => {
    const { client, call } = fakeClient({
      'crm.customer.query': { items: [{ id: 'c1', name: '甲公司' }], hasMore: false },
    })
    const s = createPickerSource(client, 'crm', manifest)
    expect(await s.search('record', '甲', { object: 'customer' })).toEqual([{ value: 'c1', label: '甲公司' }])
    expect(call).toHaveBeenCalledWith(
      'crm.customer.query',
      { fields: ['name'], limit: 20, filter: { field: 'name', op: 'contains', value: '甲' } },
      expect.anything(),
    )
  })

  it('级联选择：where 的等值条件与搜索条件 and 合并（ADR-051）', async () => {
    const { client, call } = fakeClient({ 'crm.customer.query': { items: [], hasMore: false } })
    const s = createPickerSource(client, 'crm', manifest)
    await s.search('record', '', { object: 'customer', where: { region: 'r1' } })
    expect(call.mock.calls[0]?.[1]).toEqual({
      fields: ['name'],
      limit: 20,
      filter: { field: 'region', op: 'eq', value: 'r1' },
    })
    await s.search('record', '甲', { object: 'customer', where: { region: 'r1', level: 'a' } })
    expect(call.mock.calls[1]?.[1]).toEqual({
      fields: ['name'],
      limit: 20,
      filter: {
        and: [
          { field: 'name', op: 'contains', value: '甲' },
          { field: 'region', op: 'eq', value: 'r1' },
          { field: 'level', op: 'eq', value: 'a' },
        ],
      },
    })
    await s.resolve('record', ['c1'], { object: 'customer', where: { region: 'r1' } })
    expect(call.mock.calls[2]?.[1]).toEqual({
      fields: ['name'],
      limit: 1,
      filter: {
        and: [
          { field: 'id', op: 'in', value: ['c1'] },
          { field: 'region', op: 'eq', value: 'r1' },
        ],
      },
    })
  })

  it('跨应用引用使用目标应用的能力', async () => {
    const { client, call } = fakeClient({ 'erp.customer.query': { items: [], hasMore: false } })
    const s = createPickerSource(client, 'crm', manifest)
    await s.search('record', '', { object: 'customer', app: 'erp' })
    expect(call.mock.calls[0]?.[0]).toBe('erp.customer.query')
  })

  it('解析记录显示名：filter id in ids', async () => {
    const { client, call } = fakeClient({
      'crm.customer.query': { items: [{ id: 'c1', name: '甲公司' }], hasMore: false },
    })
    const s = createPickerSource(client, 'crm', manifest)
    expect(await s.resolve('record', ['c1'], { object: 'customer' })).toEqual([{ value: 'c1', label: '甲公司' }])
    expect(call).toHaveBeenCalledWith(
      'crm.customer.query',
      { fields: ['name'], limit: 1, filter: { field: 'id', op: 'in', value: ['c1'] } },
      expect.anything(),
    )
  })

  it('同一时刻的多次记录解析合并为一次查询（明细子表每行一个选择器）', async () => {
    const { client, call } = fakeClient({
      'crm.customer.query': {
        items: [
          { id: 'c1', name: '甲公司' },
          { id: 'c2', name: '乙公司' },
        ],
        hasMore: false,
      },
    })
    const s = createPickerSource(client, 'crm', manifest)
    const [a, b, c] = await Promise.all([
      s.resolve('record', ['c1'], { object: 'customer' }),
      s.resolve('record', ['c2', 'c1'], { object: 'customer' }),
      s.resolve('record', ['c2'], { object: 'customer' }),
    ])
    expect(a).toEqual([{ value: 'c1', label: '甲公司' }])
    expect(b).toEqual([
      { value: 'c2', label: '乙公司' },
      { value: 'c1', label: '甲公司' },
    ])
    expect(c).toEqual([{ value: 'c2', label: '乙公司' }])
    expect(call).toHaveBeenCalledTimes(1)
    expect(call.mock.calls[0]?.[1]).toEqual({
      fields: ['name'],
      limit: 2,
      filter: { field: 'id', op: 'in', value: ['c1', 'c2'] },
    })
  })

  it('解析人员显示名：platform.user.lookup 一次批量（任何已登录用户可调用，第 10.13 节）', async () => {
    const { client, call } = fakeClient({
      'platform.user.lookup': { items: [{ id: 'u1', displayName: '张三', status: 'active' }] },
    })
    const s = createPickerSource(client, 'crm', manifest)
    expect(await s.resolve('user', ['u1', 'u2'])).toEqual([{ value: 'u1', label: '张三' }])
    expect(call).toHaveBeenCalledWith('platform.user.lookup', { ids: ['u1', 'u2'] }, expect.anything())
  })

  it('上传：file.upload 后 PUT 到 uploadUrl（第 13.1.3 节）', async () => {
    const { client, call, upload } = fakeClient({
      'crm.file.upload': { fileId: 'f1', uploadUrl: '/files/f1', uploadToken: 't', expiresAt: 'x' },
    })
    const s = createPickerSource(client, 'crm', manifest)
    const file = new File(['abc'], '合同.pdf', { type: 'application/pdf' })
    expect(await s.upload({ object: 'customer', field: 'contract' }, file)).toEqual({ id: 'f1', name: '合同.pdf' })
    expect(call).toHaveBeenCalledWith(
      'crm.file.upload',
      { object: 'customer', field: 'contract', name: '合同.pdf', size: 3, mime: 'application/pdf' },
      expect.objectContaining({ idempotencyKey: expect.any(String) }),
    )
    expect(upload).toHaveBeenCalledWith('/files/f1', 't', file, undefined)
  })
})
