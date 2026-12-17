import type { OrgDepartment } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { departmentTreeOptions, departmentTreeRows } from './tree.ts'

const d = (id: string, parentId: string | null, status = 'active'): OrgDepartment => ({
  id,
  parentId,
  name: id.toUpperCase(),
  code: null,
  leaderId: null,
  sort: 0,
  status,
  depth: 0,
})

describe('部门树 → antd 组件数据', () => {
  const flat = [d('a', null), d('b', 'a'), d('c', 'b', 'archived')]
  it('departmentTreeOptions：TreeSelect 选项；exclude 的部门及其下级不出现（移动时不能移到自身下级）', () => {
    expect(departmentTreeOptions(flat)).toEqual([
      {
        value: 'a',
        title: 'A',
        disabled: false,
        children: [{ value: 'b', title: 'B', disabled: false, children: [{ value: 'c', title: 'C', disabled: true }] }],
      },
    ])
    expect(departmentTreeOptions(flat, 'b')).toEqual([{ value: 'a', title: 'A', disabled: false }])
  })
  it('departmentTreeRows：表格树数据，叶子没有 children 键', () => {
    const rows = departmentTreeRows(flat)
    expect(rows[0]?.key).toBe('a')
    expect(rows[0]?.children?.[0]?.children?.[0]?.key).toBe('c')
    expect(rows[0]?.children?.[0]?.children?.[0]).not.toHaveProperty('children')
  })
})
