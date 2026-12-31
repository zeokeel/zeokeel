import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AppItemV2, createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../shared/testing.tsx'
import { SidebarNav } from './Sidebar.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function render(node: ReactNode, path: string, abilities: string[] = []) {
  const qc = new QueryClient()
  qc.setQueryData(['capabilities', ''], new Set<string>())
  qc.setQueryData(PERMISSIONS_QUERY_KEY, { abilities, apps: [] })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    path,
  )
}

describe('统一外壳的二级侧栏（ADR-424）', () => {
  it('管理后台：顶部 "返回 AI"，下面是管理分组导航；没有 "工作台"', async () => {
    const html = await render(
      <SidebarNav context={{ kind: 'admin' }} canSeeTemplates={false} apps={[]} />,
      '/admin/users',
      ['admin.users', 'admin.departments', 'admin.ai'],
    )
    expect(html).toMatch(/data-action="back-to-ai"[^>]*>.*返回 AI/s)
    expect(html).toContain('data-zk="admin-nav"')
    expect(html).toContain('href="/admin/users"')
    expect(html.indexOf('back-to-ai')).toBeLessThan(html.indexOf('admin-nav'))
    expect(html).not.toContain('>工作台<')
  })

  it('管理后台导航平铺：各分组是标题、入口全部直接可见，不用展开（ADR-490）', async () => {
    const html = await render(
      <SidebarNav context={{ kind: 'admin' }} canSeeTemplates={false} apps={[]} />,
      '/admin/users',
      ['admin.users', 'admin.departments', 'admin.ai', 'admin.audit', 'admin.system'],
    )
    // 当前页不在的分组（AI 助理、审计与系统）里的入口也已渲染
    expect(html).toContain('href="/admin/models"')
    expect(html).toContain('href="/admin/audit"')
    expect(html).not.toContain('ant-menu-submenu')
    expect(html).toMatch(/ant-menu-item-group-title[^>]*>[^<]*成员与权限/)
    // 顶部是 "概览"（/admin）与只有一项的分组（如 "应用"），都在第一个分组标题之前
    const firstGroup = html.indexOf('ant-menu-item-group-title')
    expect(html.indexOf('href="/admin"')).toBeGreaterThan(-1)
    expect(html.indexOf('href="/admin"')).toBeLessThan(firstGroup)
  })

  it('只有一项的分组排在顶部，不混进上一个分组下面', async () => {
    const html = await render(<SidebarNav context={{ kind: 'admin' }} canSeeTemplates={false} apps={[]} />, '/admin', [
      'admin.users',
      'admin.departments',
      'admin.apps',
    ])
    expect(html.indexOf('href="/admin/apps"')).toBeLessThan(html.indexOf('ant-menu-item-group-title'))
  })

  it('个人设置：顶部 "返回 AI"', async () => {
    const html = await render(<SidebarNav context={{ kind: 'me' }} canSeeTemplates={false} apps={[]} />, '/me/security')
    expect(html).toContain('data-action="back-to-ai"')
    expect(html).not.toContain('>工作台<')
  })

  it('不能用个人助理时（AI 侧栏不可用）：我的应用、模板库、新建应用等主导航，没有 "工作台" 与管理项', async () => {
    const html = await render(<SidebarNav context={{ kind: 'ai' }} canSeeTemplates canCreate apps={[]} />, '/apps', [
      'admin.users',
    ])
    expect(html).toContain('href="/apps"')
    expect(html).toContain('href="/templates"')
    expect(html).toContain('href="/new"')
    expect(html).not.toContain('>工作台<')
    expect(html).not.toContain('href="/admin/users"')
    expect(html).not.toContain('data-action="back-to-ai"')
  })

  it('构建工作室：AI 优先，手动编辑收进折叠子菜单；进入手动编辑页时自动展开（ADR-555）', async () => {
    const app = {
      key: 'crm',
      name: '客户关系管理',
      status: 'active',
      origin: 'blank',
      hasDraft: false,
      myAccess: { admin: true, develop: true, manage: true, prod: true, test: true },
    } as AppItemV2
    const nav = (path: string) =>
      render(<SidebarNav context={{ kind: 'studio', app: 'crm' }} canSeeTemplates={false} apps={[app]} />, path)
    const overview = await nav('/studio/crm')
    expect(overview).toContain('href="/studio/crm/build"')
    expect(overview).toContain('AI 构建')
    expect(overview).toContain('ant-menu-submenu')
    expect(overview).toContain('手动编辑')
    expect(overview).not.toContain('href="/studio/crm/model"')
    const manual = await nav('/studio/crm/model')
    expect(manual).toContain('href="/studio/crm/model"')
    expect(manual).toContain('href="/studio/crm/settings"')
  })
})
