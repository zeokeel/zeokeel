import { describe, expect, it } from 'vitest'
import {
  appPermission,
  EMPTY_PERMISSIONS,
  fetchMePermissions,
  hasAbility,
  hasAnyAdminAbility,
  normalizePermissions,
} from './permissions.ts'

describe('platform.me.permissions（第 8.11 节 "平台权限集"，ADR-232）', () => {
  it('fetchMePermissions 调用 platform.me.permissions 并补齐缺省字段', async () => {
    const calls: string[] = []
    const client = {
      call: async <T>(cap: string): Promise<T> => {
        calls.push(cap)
        return { abilities: ['build'], apps: [{ key: 'asset', name: '固定资产', manage: true }] } as T
      },
    }
    const p = await fetchMePermissions(client)
    expect(calls).toEqual(['platform.me.permissions'])
    expect(p.abilities).toEqual(['build'])
    expect(p.billing).toBe('self')
    expect(p.mcpAccess).toBe('none')
    expect(p.orgScope).toEqual([])
    expect(p.platformRoles).toEqual([])
    expect(p.apps[0]).toMatchObject({ key: 'asset', use: false, develop: false, manage: true, roles: [] })
  })

  it('缺省为最小权限：未知 billing / mcpAccess 取 self / none', () => {
    const p = normalizePermissions({ billing: 'boss', mcpAccess: 'root' })
    expect(p.billing).toBe('self')
    expect(p.mcpAccess).toBe('none')
    expect(normalizePermissions(null)).toEqual(EMPTY_PERMISSIONS)
  })

  it('hasAbility / hasAnyAdminAbility / appPermission', () => {
    const p = normalizePermissions({ abilities: ['me.mcp', 'admin.audit'], apps: [{ key: 'crm', develop: true }] })
    expect(hasAbility(p, 'me.mcp')).toBe(true)
    expect(hasAbility(p, 'build')).toBe(false)
    expect(hasAbility(undefined, 'me.mcp')).toBe(false)
    expect(hasAnyAdminAbility(p)).toBe(true)
    expect(hasAnyAdminAbility(normalizePermissions({ abilities: ['me.mcp'] }))).toBe(false)
    expect(appPermission(p, 'crm')?.develop).toBe(true)
    expect(appPermission(p, 'none')).toBeUndefined()
  })
})
