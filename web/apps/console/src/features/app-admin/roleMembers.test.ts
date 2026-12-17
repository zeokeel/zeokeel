import type { AppRoleItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  canBindRole,
  defaultRoleName,
  groupRoles,
  isHighRole,
  roleAccessFrom,
  roleRef,
  sourceText,
} from './roleMembers.ts'

const role = (x: Partial<AppRoleItem> & { name: string }): AppRoleItem => ({
  id: `r_${x.name}`,
  title: x.name,
  builtin: false,
  memberCount: 0,
  ...x,
})

const owner = role({ id: 'rol_admin', name: 'admin', title: '应用负责人', builtin: true, level: 'owner' })
const dev = role({ id: 'rol_developer', name: 'developer', title: '应用开发者', builtin: true, level: 'developer' })
const biz = role({ id: 'rol_biz_admin', name: 'biz_admin', title: '业务管理员', builtin: true, level: 'biz_admin' })
const staff = role({ name: 'staff', title: '员工', level: 'business', default: true })
const keeper = role({ name: 'keeper', title: '资产管理员', level: 'business' })

describe('角色分组与默认选中（ADR-231）', () => {
  it('内置角色与业务角色分两组，保持原顺序', () => {
    const g = groupRoles([owner, dev, biz, keeper, staff])
    expect(g.builtin.map((r) => r.name)).toEqual(['admin', 'developer', 'biz_admin'])
    expect(g.business.map((r) => r.name)).toEqual(['keeper', 'staff'])
  })
  it('默认选中 DSL 标记 default 的业务角色', () => {
    expect(defaultRoleName([owner, dev, biz, keeper, staff])).toBe('staff')
  })
  it('没有默认业务角色时不选中任何角色（尤其不能是负责人）', () => {
    expect(defaultRoleName([owner, keeper])).toBeUndefined()
    expect(defaultRoleName([owner])).toBeUndefined()
  })
  it('内置角色即使误带 default 也不默认选中', () => {
    expect(defaultRoleName([{ ...owner, default: true }])).toBeUndefined()
  })
})

describe('高权限与授予权限（第 8.3.1 节）', () => {
  it('内置角色是高权限；旧后端缺 level 时按 builtin 判定', () => {
    expect(isHighRole(owner)).toBe(true)
    expect(isHighRole(biz)).toBe(true)
    expect(isHighRole(staff)).toBe(false)
    expect(isHighRole({ ...owner, level: undefined })).toBe(true)
  })
  it('负责人可授予全部角色；业务管理员只能授予业务角色；开发者只读', () => {
    const o = roleAccessFrom({ prod: true, test: true, admin: true, owner: true, develop: false, manage: true })
    const b = roleAccessFrom({ prod: true, test: false, admin: false, owner: false, develop: false, manage: true })
    const d = roleAccessFrom({ prod: true, test: true, admin: false, owner: false, develop: true, manage: false })
    expect([canBindRole(owner, o), canBindRole(staff, o)]).toEqual([true, true])
    expect([canBindRole(owner, b), canBindRole(biz, b), canBindRole(staff, b)]).toEqual([false, false, true])
    expect([canBindRole(owner, d), canBindRole(staff, d)]).toEqual([false, false])
  })
  it('旧后端只有 myAccess.admin：按负责人处理', () => {
    const a = roleAccessFrom({ prod: true, test: true, admin: true })
    expect(a).toEqual({ owner: true, manage: true })
    expect(roleAccessFrom(undefined)).toEqual({ owner: false, manage: false })
  })
  it('内置角色按稳定 ID 引用，业务角色按名称（ADR-228）', () => {
    expect(roleRef(owner)).toBe('rol_admin')
    expect(roleRef(staff)).toBe('staff')
  })
})

describe('角色来源说明（ADR-239）', () => {
  const t = (k: string, o: Record<string, string>) => `${k}${Object.keys(o).length ? JSON.stringify(o) : ''}`
  it('直接、用户组、部门（含下级）、测试版隐式', () => {
    expect(sourceText(t, { type: 'user' })).toBe('appRoles.source.user')
    expect(sourceText(t, { type: 'group', name: '销售组' })).toBe('appRoles.source.group{"name":"销售组"}')
    expect(sourceText(t, { type: 'department', name: '华东销售部', includeSubDepartments: true })).toBe(
      'appRoles.source.departmentWithChildren{"name":"华东销售部"}',
    )
    expect(sourceText(t, { type: 'implicit' })).toBe('appRoles.source.implicit')
  })
  it('按部门授予时附负责的部门', () => {
    expect(sourceText(t, { type: 'user', scopeDepartmentName: '华南' })).toBe(
      'appRoles.source.user · appRoles.scopeOf{"dept":"华南"}',
    )
  })
})
