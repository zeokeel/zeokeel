import type { ApiToken } from '@zeokeel/api-client'
import { normalizePermissions } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { ApiTokenTable, TokenCreatedView, TokenScopeTags } from '../../shared/ApiTokenParts.tsx'
import { renderHtml } from '../../shared/testing.tsx'
import { scopeApps } from './ApiTokensPage.tsx'

const tok = (over: Partial<ApiToken>): ApiToken => ({
  id: 't1',
  kind: 'personal',
  userId: 'u1',
  name: '报表脚本',
  displayPrefix: 'zkp_ABCDEFGH',
  scopes: ['app:crm:read'],
  expiresAt: '2027-01-01T00:00:00Z',
  createdAt: '2026-12-01T00:00:00Z',
  status: 'active',
  ...over,
})

describe('API 令牌界面（ADR-080）', () => {
  it('访问范围以业务语言显示，不显示 scope 写法', async () => {
    const html = await renderHtml(
      <TokenScopeTags scopes={['platform:read', 'app:crm:write']} appName={(k) => (k === 'crm' ? '客户管理' : k)} />,
    )
    expect(html).toContain('平台 · 只读')
    expect(html).toContain('客户管理 · 读写')
    expect(html).not.toContain('app:crm:write')
  })

  it('列表：前缀、从未使用、有效的可吊销，已吊销的不可', async () => {
    const html = await renderHtml(
      <ApiTokenTable
        items={[tok({}), tok({ id: 't2', name: '旧令牌', status: 'revoked' })]}
        appName={(k) => k}
        onRevoke={() => {}}
      />,
    )
    expect(html).toContain('zkp_ABCDEFGH…')
    expect(html).toContain('从未使用')
    expect(html).toContain('已吊销')
    // 吊销收在行内 "更多" 菜单中（ADR-135）
    expect(html.match(/data-action="row-more"/g)?.length).toBe(1)
  })

  it('新令牌只显示一次并给出调用示例', async () => {
    const html = await renderHtml(<TokenCreatedView token="zkp_SECRET" site="https://h" scopes={['app:crm:read']} />)
    expect(html).toContain('只显示这一次')
    expect(html).toContain('zkp_SECRET')
    expect(html).toContain('/api/capabilities?app=crm')
  })

  it('可选的应用：本人有角色的已启用应用；应用管理员可授予管理级别', () => {
    expect(
      scopeApps([
        { key: 'crm', name: '客户', status: 'active', myAccess: { prod: true, test: false, admin: true } },
        { key: 'hr', name: '人事', status: 'active', myAccess: { prod: true, test: false, admin: false } },
        { key: 'oa', name: '办公', status: 'active', myAccess: { prod: false, test: true, admin: false } },
        { key: 'x', name: 'X', status: 'disabled', myAccess: { prod: true, test: false, admin: false } },
      ]),
    ).toEqual([
      { key: 'crm', name: '客户', max: 'admin' },
      { key: 'hr', name: '人事', max: 'write' },
    ])
  })

  it('管理级别按权限集：负责人、开发者、业务管理员（develop || manage，第 8.3.1 节）', () => {
    const items = ['a', 'b', 'c', 'd'].map((key) => ({
      key,
      name: key,
      status: 'active',
      myAccess: { prod: true, test: false, admin: false },
    }))
    const perms = normalizePermissions({
      apps: [
        { key: 'a', owner: true, develop: true, manage: true },
        { key: 'b', develop: true },
        { key: 'c', manage: true },
        { key: 'd', use: true },
      ],
    })
    expect(scopeApps(items, perms).map((a) => a.max)).toEqual(['admin', 'admin', 'admin', 'write'])
  })
})
