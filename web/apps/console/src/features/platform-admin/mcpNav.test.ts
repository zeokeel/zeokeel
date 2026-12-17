import { describe, expect, it } from 'vitest'
import { adminSections } from '../../shell/consoleNav.ts'
import { permsOf } from '../../test-fixtures/permissions.fixtures.ts'
import { features } from '../index.ts'
import { visibleNav } from '../nav.ts'

describe('平台管理导航中的 "在其他 AI 工具中使用"（MCP 访问）', () => {
  const nav = features.nav
  const mcp = nav.find((i) => i.key === 'mcp' && i.group === 'platform-admin')
  it('路径 /admin/mcp，归入 "开放接口" 分组（用户追加 3）；连接器与机器人 = 连接器目录、外部服务、企业机器人', () => {
    expect(mcp?.path).toBe('/admin/mcp')
    expect(mcp?.group).toBe('platform-admin')
    expect(mcp?.label).toBe('mcp.title')
    const sections = adminSections(nav.filter((i) => i.group === 'platform-admin'))
    expect(sections.find((s) => s.key === 'integration')?.items.map((i) => i.key)).toEqual([
      'connector-catalog',
      'federation',
      'bots',
    ])
    expect(sections.find((s) => s.key === 'open')?.items.map((i) => i.key)).toEqual(['oauth-clients', 'mcp'])
  })

  it('平台管理员与分级管理员可见（权限集 admin.mcp）；审计员与权限集未加载时不可见', () => {
    const keys = (perms?: ReturnType<typeof permsOf>) =>
      visibleNav(nav, 'platform-admin', perms ? { perms } : {}).map((i) => i.key)
    expect(keys(permsOf('platformAdmin'))).toContain('mcp')
    expect(keys(permsOf('orgAdmin'))).toContain('mcp')
    expect(keys(permsOf('auditor'))).not.toContain('mcp')
    expect(keys()).not.toContain('mcp')
  })
})
