import { describe, expect, it } from 'vitest'
import type { UiManifest } from './manifest.ts'
import {
  ASSIGN_FIELD,
  assignArgs,
  assignSchema,
  deleteArgs,
  deletedByMeArgs,
  recordOps,
  recordTitleOf,
  restoreArgs,
} from './recordOps.ts'

const m = {
  objects: {
    customer: {
      title: '客户',
      titleField: 'name',
      schema: { type: 'object', properties: { name: { type: 'string', title: '客户名称' } } },
    },
    note: { title: '备注', schema: { type: 'object', properties: { body: { type: 'string' } } } },
  },
} as unknown as UiManifest

describe('recordOps：按能力决定记录操作（ADR-115、116）', () => {
  it('有哪个能力就给哪个操作；最近删除需要同时能删除与恢复（includeDeleted 需要 delete 权限）', () => {
    const caps = new Set(['crm.customer.assign', 'crm.customer.delete', 'crm.customer.restore'])
    expect(recordOps('crm', 'customer', caps)).toEqual({ assign: true, delete: true, restore: true, recover: true })
    expect(recordOps('crm', 'customer', new Set(['crm.customer.restore']))).toEqual({
      assign: false,
      delete: false,
      restore: true,
      recover: false,
    })
    expect(recordOps('crm', 'customer', undefined)).toEqual({
      assign: false,
      delete: false,
      restore: false,
      recover: false,
    })
  })
})

describe('assign / delete / restore 的参数', () => {
  it('assign 带行版本与新负责人', () => {
    expect(assignArgs({ id: 'r1', row_version: 3, name: 'x' }, 'u2')).toEqual({
      id: 'r1',
      row_version: 3,
      owner_id: 'u2',
    })
  })
  it('delete 带行版本；没有行版本时只带 id', () => {
    expect(deleteArgs({ id: 'r1', row_version: 3 })).toEqual({ id: 'r1', row_version: 3 })
    expect(deleteArgs({ id: 'r1' })).toEqual({ id: 'r1' })
  })
  it('restore 只要 id', () => {
    expect(restoreArgs('r1')).toEqual({ id: 'r1' })
  })
  it('选人表单：一个必填的人员字段', () => {
    const s = assignSchema('新负责人')
    expect(s.required).toEqual([ASSIGN_FIELD])
    expect(s.properties?.[ASSIGN_FIELD]).toMatchObject({ 'x-zeokeel-type': 'user', format: 'uuid', title: '新负责人' })
  })
})

describe('deletedByMeArgs：最近删除只列本人删除的记录，按删除时间倒序', () => {
  it('带 includeDeleted、deleted_at 非空且 deleted_by = $me', () => {
    expect(deletedByMeArgs(m, 'customer')).toEqual({
      fields: ['id', 'name', 'deleted_at'],
      includeDeleted: true,
      filter: {
        and: [
          { field: 'deleted_at', op: 'is_null', value: false },
          { field: 'deleted_by', op: 'eq', value: '$me' },
        ],
      },
      sort: [{ field: 'deleted_at', dir: 'desc' }],
      limit: 50,
    })
  })
  it('没有标题字段时只取 id 与删除时间', () => {
    expect(deletedByMeArgs(m, 'note').fields).toEqual(['id', 'deleted_at'])
  })
})

describe('recordTitleOf：提示中的记录名', () => {
  it('取标题字段，没有时为对象名', () => {
    expect(recordTitleOf(m, 'customer', { id: 'r1', name: '甲公司' })).toBe('甲公司')
    expect(recordTitleOf(m, 'customer', { id: 'r1', name: '' })).toBe('客户')
    expect(recordTitleOf(m, 'note', { id: 'r1' })).toBe('备注')
  })
})
