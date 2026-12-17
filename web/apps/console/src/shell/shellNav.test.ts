import { describe, expect, it } from 'vitest'
import type { NavItem } from '../features/types.ts'
import { adminEntryHref, shellContext } from './shellNav.ts'

const item = (key: string, path: string): NavItem => ({ key, group: 'platform-admin', label: key, path })

describe('统一外壳的侧栏位置（ADR-424）', () => {
  it('管理后台、个人设置、构建工作室各有自己的侧栏；其余（AI 对话、我的应用等）是 AI 侧栏', () => {
    expect(shellContext('/admin/users')).toEqual({ kind: 'admin' })
    expect(shellContext('/admin/integrations/bots')).toEqual({ kind: 'admin' })
    expect(shellContext('/me/security')).toEqual({ kind: 'me' })
    expect(shellContext('/studio/crm/roles')).toEqual({ kind: 'studio', app: 'crm' })
    expect(shellContext('/assistant/c/c1')).toEqual({ kind: 'ai' })
    expect(shellContext('/apps')).toEqual({ kind: 'ai' })
    expect(shellContext('/')).toEqual({ kind: 'ai' })
    // /administrator 之类不算管理后台
    expect(shellContext('/administrator')).toEqual({ kind: 'ai' })
  })

  it('"管理后台" 入口指向第一个可见分组的第一项；没有管理项时没有入口', () => {
    expect(adminEntryHref([])).toBeUndefined()
    // 分组顺序：组织 → 应用 → …（不是输入顺序）
    expect(adminEntryHref([item('models', '/admin/models'), item('users', '/admin/users')])).toBe('/admin/users')
    expect(adminEntryHref([item('audit', '/admin/audit')])).toBe('/admin/audit')
  })
})
