import { describe, expect, it } from 'vitest'
import { capabilityId, queryArgs } from './data.ts'

describe('数据能力', () => {
  it('能力 ID', () => {
    expect(capabilityId('crm', 'opportunity', 'query')).toBe('crm.opportunity.query')
    expect(capabilityId('crm', 'ui', 'manifest')).toBe('crm.ui.manifest')
  })

  it('非法名称报错', () => {
    expect(() => capabilityId('CRM', 'x', 'query')).toThrow()
    expect(() => capabilityId('crm', 'a.b', 'query')).toThrow()
    expect(() => capabilityId('crm', '', 'query')).toThrow()
  })

  it('query 参数（第 7.2 节）', () => {
    expect(queryArgs({ fields: ['name', 'stage'] })).toEqual({ fields: ['name', 'stage'], limit: 50 })
    expect(queryArgs({ fields: ['name'], cursor: 'abc', limit: 500 })).toEqual({
      fields: ['name'],
      limit: 200,
      cursor: 'abc',
    })
    expect(queryArgs({ fields: ['name'], expand: ['customer'] })).toEqual({
      fields: ['name'],
      limit: 50,
      expand: ['customer'],
    })
  })

  it('expand 最多 5 个', () => {
    expect(queryArgs({ fields: [], expand: ['a', 'b', 'c', 'd', 'e', 'f'] }).expand).toEqual(['a', 'b', 'c', 'd', 'e'])
  })

  it('filter 与 sort：sort 最多 3 项（第 7.2.2 节）', () => {
    const filter = { field: 'stage', op: 'eq', value: 'a' }
    expect(
      queryArgs({
        fields: ['name'],
        filter,
        sort: [
          { field: 'a', dir: 'asc' },
          { field: 'b', dir: 'desc' },
          { field: 'c', dir: 'asc' },
          { field: 'd', dir: 'asc' },
        ],
      }),
    ).toEqual({
      fields: ['name'],
      limit: 50,
      filter,
      sort: [
        { field: 'a', dir: 'asc' },
        { field: 'b', dir: 'desc' },
        { field: 'c', dir: 'asc' },
      ],
    })
    expect(queryArgs({ fields: ['name'], sort: [] })).toEqual({ fields: ['name'], limit: 50 })
  })
})
