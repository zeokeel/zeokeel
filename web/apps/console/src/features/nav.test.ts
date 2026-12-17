import { normalizePermissions } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { navHref, requiresState, selectedNavKey, visibleNav } from './nav.ts'
import type { NavItem } from './types.ts'

const items: NavItem[] = [
  {
    key: 'users',
    group: 'platform-admin',
    label: 'admin.users',
    path: '/admin/users',
    requires: { capability: 'platform.user.list' },
  },
  {
    key: 'audit',
    group: 'platform-admin',
    label: 'audit.title',
    path: '/admin/audit',
    requires: { ability: 'admin.audit' },
  },
  { key: 'jobs', group: 'platform-admin', label: 'jobs.title', path: '/admin/jobs' },
  {
    key: 'roles',
    group: 'app-admin',
    label: 'roles',
    path: 'admin/roles',
    requires: { capability: '{app}.role.list' },
  },
  {
    key: 'either',
    group: 'app-admin',
    label: 'e',
    path: 'admin/e',
    requires: { capability: ['{app}.trash.list', '{app}.x'] },
  },
]

const perms = (abilities: string[], apps: unknown[] = []) => normalizePermissions({ abilities, apps })

describe('visibleNav（按权限过滤导航，第 12.1 节第 4 条、第 12.11.5 节）', () => {
  it('capability：在 /api/capabilities 返回的集合中才显示', () => {
    const v = visibleNav(items, 'platform-admin', { caps: new Set(['platform.user.list']), perms: perms([]) })
    expect(v.map((i) => i.key)).toEqual(['users', 'jobs'])
  })

  it('ability：平台权限集含该项才显示（不看角色名）', () => {
    const v = visibleNav(items, 'platform-admin', { caps: new Set(), perms: perms(['admin.audit']) })
    expect(v.map((i) => i.key)).toEqual(['audit', 'jobs'])
  })

  it('应用分组中的 {app} 替换为当前应用；数组表示任一', () => {
    const v = visibleNav(items, 'app-admin', { app: 'crm', caps: new Set(['crm.role.list', 'crm.x']) })
    expect(v.map((i) => i.key)).toEqual(['roles', 'either'])
    expect(visibleNav(items, 'app-admin', { app: 'hr', caps: new Set(['crm.role.list']) })).toEqual([])
  })

  it('能力集合、权限集未加载时隐藏需要它们的项', () => {
    const v = visibleNav(items, 'platform-admin', {})
    expect(v.map((i) => i.key)).toEqual(['jobs'])
  })
})

describe('requiresState（导航与路由守卫共用的判定，ADR-232）', () => {
  const p = perms(['admin.users'], [{ key: 'crm', manage: true }])
  it('没有 requires：ok', () => {
    expect(requiresState(undefined, {})).toBe('ok')
  })
  it('需要的数据未加载：loading；加载后按条件给出 ok / denied', () => {
    expect(requiresState({ ability: 'admin.users' }, {})).toBe('loading')
    expect(requiresState({ ability: 'admin.users' }, { perms: p })).toBe('ok')
    expect(requiresState({ ability: ['admin.apps', 'admin.users'] }, { perms: p })).toBe('ok')
    expect(requiresState({ ability: 'admin.apps' }, { perms: p })).toBe('denied')
    expect(requiresState({ capability: 'x' }, { perms: p })).toBe('loading')
    expect(requiresState({ capability: 'x' }, { caps: new Set() })).toBe('denied')
  })
  it('appAbility：按当前应用的 apps[] 摘要（任一）', () => {
    expect(requiresState({ appAbility: 'manage' }, { app: 'crm', perms: p })).toBe('ok')
    expect(requiresState({ appAbility: 'develop' }, { app: 'crm', perms: p })).toBe('denied')
    expect(requiresState({ appAbility: ['develop', 'manage'] }, { app: 'crm', perms: p })).toBe('ok')
    expect(requiresState({ appAbility: 'manage' }, { app: 'hr', perms: p })).toBe('denied')
  })
  it('多个条件同时给出时全部满足', () => {
    expect(requiresState({ ability: 'admin.users', capability: 'c' }, { perms: p, caps: new Set(['c']) })).toBe('ok')
    expect(requiresState({ ability: 'admin.users', capability: 'c' }, { perms: p, caps: new Set() })).toBe('denied')
  })
})

describe('navHref / selectedNavKey', () => {
  it('应用管理分组的相对路径拼到构建工作室 /studio/:app 下（v2）', () => {
    expect(navHref(items[3] as NavItem, 'my app')).toBe('/studio/my%20app/admin/roles')
    expect(navHref(items[0] as NavItem)).toBe('/admin/users')
  })

  it('选中路径前缀最长的项', () => {
    const list: NavItem[] = [
      { key: 'admin', group: 'main', label: '', path: '/admin' },
      { key: 'users', group: 'main', label: '', path: '/admin/users' },
      { key: 'home', group: 'main', label: '', path: '/' },
    ]
    expect(selectedNavKey(list, '/admin/users/u1')).toBe('users')
    expect(selectedNavKey(list, '/admin/usersx')).toBe('admin')
    expect(selectedNavKey(list, '/admin')).toBe('admin')
    expect(selectedNavKey(list, '/')).toBe('home')
    expect(selectedNavKey(list, '/me')).toBe(undefined)
  })
})
