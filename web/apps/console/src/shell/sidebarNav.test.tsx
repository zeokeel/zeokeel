import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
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
})
