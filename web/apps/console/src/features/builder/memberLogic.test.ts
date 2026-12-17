import type { AppRoleItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import type { CopyRow } from './logic.ts'
import { invitableRoles, splitHighCopyRows } from './memberLogic.ts'

const roles: AppRoleItem[] = [
  { id: 'rol_admin', name: 'admin', title: '应用负责人', builtin: true, memberCount: 1, level: 'owner' },
  { id: 'rol_developer', name: 'developer', title: '应用开发者', builtin: true, memberCount: 0 },
  { id: 'r1', name: 'staff', title: '员工', builtin: false, memberCount: 0, level: 'business' },
]

const row = (role: string): CopyRow => ({
  key: `${role}/user/u1`,
  role,
  roleTitle: role,
  subjectType: 'user',
  subjectId: 'u1',
  displayName: '张三',
  includeSubDepartments: false,
})

describe('测试版成员（ADR-231）', () => {
  it('测试版邀请只列业务角色', () => {
    expect(invitableRoles(roles, 'test').map((r) => r.name)).toEqual(['staff'])
  })
  it('正式版邀请同样不在此处授予内置角色（内置角色在 "角色与成员" 页单独授予）', () => {
    expect(invitableRoles(roles, 'prod').map((r) => r.name)).toEqual(['staff'])
  })
  it('复制到正式版跳过高权限角色的行，并给出跳过数', () => {
    const out = splitHighCopyRows([row('admin'), row('staff'), row('developer')], roles)
    expect(out.rows.map((r) => r.role)).toEqual(['staff'])
    expect(out.skipped).toBe(2)
  })
  it('测试版角色在正式版不存在时按名称判断不出等级：保守地按业务角色处理', () => {
    expect(splitHighCopyRows([row('other')], roles).skipped).toBe(0)
  })
})
