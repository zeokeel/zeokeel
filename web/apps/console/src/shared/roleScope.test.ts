import { describe, expect, it } from 'vitest'
import { memberKey, roleBindArgs, roleBindBlocker, roleUnbindArgs } from './roleScope.ts'

describe('按部门授予的角色（ADR-071）', () => {
  const base = { role: 'dept_manager', subjectType: 'user' as const, subjectId: 'u1' }
  it('普通角色：不带部门参数', () => {
    expect(roleBindArgs(base, false, { departmentId: 'd1', includeChildren: true })).toEqual(base)
    expect(roleBindBlocker(false, { includeChildren: false })).toBeUndefined()
  })
  it('按部门授予的角色：必须选部门，带 scopeDepartmentId / scopeIncludeChildren', () => {
    expect(roleBindBlocker(true, { includeChildren: true })).toBe('appRoles.scopeRequired')
    expect(roleBindBlocker(true, { departmentId: 'd1', includeChildren: true })).toBeUndefined()
    expect(roleBindArgs(base, true, { departmentId: 'd1', includeChildren: true })).toEqual({
      ...base,
      scopeDepartmentId: 'd1',
      scopeIncludeChildren: true,
    })
  })
  it('部门成员绑定保留 includeSubDepartments', () => {
    const dept = { role: 'r', subjectType: 'department' as const, subjectId: 'd9', includeSubDepartments: true }
    expect(roleBindArgs(dept, false, { includeChildren: false })).toEqual(dept)
  })
  it('同一成员在不同部门的绑定是不同的行；移除时带上部门', () => {
    const m = { subjectType: 'user' as const, subjectId: 'u1', scopeDepartmentId: 'd1' }
    expect(memberKey(m)).toBe('user/u1/d1')
    expect(memberKey({ subjectType: 'user', subjectId: 'u1' })).toBe('user/u1/')
    expect(roleUnbindArgs('r', m)).toEqual({ role: 'r', subjectType: 'user', subjectId: 'u1', scopeDepartmentId: 'd1' })
    expect(roleUnbindArgs('r', { subjectType: 'user', subjectId: 'u1' })).toEqual({
      role: 'r',
      subjectType: 'user',
      subjectId: 'u1',
    })
  })
})
