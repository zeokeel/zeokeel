import { normalizePermissions } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { appAccess } from './permissions.ts'

describe('移动端应用入口权限（platform.me.permissions.apps[]，ADR-232）', () => {
  it('按权限集的 develop / manage，不看角色名', () => {
    const p = normalizePermissions({ apps: [{ key: 'crm', manage: true }] })
    expect(appAccess(p, 'crm')).toEqual({ develop: false, manage: true })
    expect(appAccess(p, 'hr')).toEqual({ develop: false, manage: false })
  })
  it('权限集未列出时回退到 myAccess（admin 视为负责人）', () => {
    expect(appAccess(undefined, 'crm', { myAccess: { prod: true, test: true, admin: true } })).toEqual({
      develop: true,
      manage: true,
    })
  })
})
