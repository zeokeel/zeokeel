import type { OrgDepartment } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { buildAdminScope, canAddUnder, canManageDept, companyOfDept } from './adminScope.ts'
import { departmentTreeOptions } from './tree.ts'

const d = (id: string, parentId: string | null, isCompany = false): OrgDepartment => ({
  id,
  parentId,
  name: id.toUpperCase(),
  code: null,
  leaderId: null,
  sort: 0,
  status: 'active',
  depth: 0,
  isCompany,
})

// G ⊃ A（公司）⊃ A1（公司）⊃ S；G ⊃ B（公司）
const flat = [d('g', null), d('a', 'g', true), d('a1', 'a', true), d('s', 'a1'), d('b', 'g', true)]

describe('分级管理员的管理范围（ADR-096）', () => {
  it('范围 = 范围根及其全部下级', () => {
    const sc = buildAdminScope(flat, ['a'])
    expect([...sc.depts].sort()).toEqual(['a', 'a1', 's'])
    expect([...sc.roots]).toEqual(['a'])
  })
  it('平台管理员（没有范围）不受限', () => {
    expect(canManageDept(undefined, 'g')).toBe(true)
    expect(canAddUnder(undefined, 'g')).toBe(true)
  })
  it('范围根只能在其下新建，不能修改、移动、归档；范围外都不行', () => {
    const sc = buildAdminScope(flat, ['a'])
    expect(canAddUnder(sc, 'a')).toBe(true)
    expect(canManageDept(sc, 'a')).toBe(false)
    expect(canManageDept(sc, 'a1')).toBe(true)
    expect(canAddUnder(sc, 'b')).toBe(false)
    expect(canManageDept(sc, 'b')).toBe(false)
  })
  it('部门选择：范围外的部门不可选', () => {
    const sc = buildAdminScope(flat, ['a1'])
    const opts = departmentTreeOptions(flat, undefined, sc.depts)
    const g = opts[0]
    expect(g?.disabled).toBe(true)
    const a = g?.children?.find((o) => o.value === 'a')
    expect(a?.disabled).toBe(true)
    expect(a?.children?.[0]?.disabled).toBe(false)
  })
})

describe('部门所属公司（ADR-095）', () => {
  it('部门自身或最近的公司祖先；没有时为空', () => {
    expect(companyOfDept(flat, 's')?.id).toBe('a1')
    expect(companyOfDept(flat, 'a')?.id).toBe('a')
    expect(companyOfDept(flat, 'g')).toBeUndefined()
  })
})
