import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { permsForRoles } from '../../test-fixtures/permissions.fixtures.ts'
import { ModelsBillingPage, ModelsHome, ModelsUsagePage } from './ModelsHome.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function render(
  node: ReactNode,
  path: string,
  seed: Array<[readonly unknown[], unknown]> = [],
  roles: string[] = ['platform_admin'],
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  qc.setQueryData(PERMISSIONS_QUERY_KEY, permsForRoles(roles))
  for (const [k, v] of seed) qc.setQueryData(k, v)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    path,
  )
}

const count = (html: string, needle: string) => html.match(new RegExp(needle, 'g'))?.length ?? 0

describe('模型与计费：PageHeader（H1）在页签条上方（第 12.11.1 节，ADR-421）', () => {
  it('/admin/models：H1「模型与计费」→ 页签条 → 模型页内容；只有页面一个大标题', async () => {
    const html = await render(<ModelsHome />, '/admin/models', [
      [
        ['platform.system.status'],
        { assistant: { enabled: true, configured: true, tokensToday: 1500, maxTokensPerDay: 200000 } },
      ],
      [['platform.settings.get', 'assistant'], { settings: {} }],
    ])
    expect(html).toContain('data-zk="models-page"')
    expect(count(html, '<h1')).toBe(1)
    const h1 = /<h1[^>]*>模型与计费<\/h1>/.exec(html)
    expect(h1).not.toBeNull()
    const headerAt = html.indexOf('data-zk="page-header"')
    const tabsAt = html.indexOf('data-zk="models-tabs"')
    const contentAt = html.indexOf('data-page="admin-ai"')
    expect(headerAt).toBeGreaterThanOrEqual(0)
    expect(tabsAt).toBeGreaterThan(headerAt)
    expect(contentAt).toBeGreaterThan(tabsAt)
    // 原模型页说明文字保留（页头 description）
    expect(html).toContain('为 AI 构建助手接入大模型服务')
  })

  it('/admin/models/billing：H1「模型与计费」→ 页签条 → 计费页内容；说明文字保留', async () => {
    const html = await render(<ModelsBillingPage />, '/admin/models/billing')
    expect(count(html, '<h1')).toBe(1)
    expect(html).toMatch(/<h1[^>]*>模型与计费<\/h1>/)
    const headerAt = html.indexOf('data-zk="page-header"')
    const tabsAt = html.indexOf('data-zk="models-tabs"')
    const contentAt = html.indexOf('data-zk="billing-page"')
    expect(tabsAt).toBeGreaterThan(headerAt)
    expect(contentAt).toBeGreaterThan(tabsAt)
    expect(html).toContain('本月花了多少、哪个部门快超预算')
  })

  it('/admin/models/usage：H1「模型与计费」→ 页签条 → 部门用量内容；说明文字保留', async () => {
    const html = await render(<ModelsUsagePage />, '/admin/models/usage')
    expect(count(html, '<h1')).toBe(1)
    expect(html).toMatch(/<h1[^>]*>模型与计费<\/h1>/)
    const headerAt = html.indexOf('data-zk="page-header"')
    const tabsAt = html.indexOf('data-zk="models-tabs"')
    const contentAt = html.indexOf('data-zk="dept-usage-page"')
    expect(tabsAt).toBeGreaterThan(headerAt)
    expect(contentAt).toBeGreaterThan(tabsAt)
    expect(html).toContain('部门本月花了多少、谁花的、会不会超预算')
  })

  it('只有一个可见页签时不显示页签条，但仍有 H1', async () => {
    const html = await render(<ModelsBillingPage />, '/admin/models/billing', [], ['auditor'])
    expect(html).toMatch(/<h1[^>]*>模型与计费<\/h1>/)
    expect(html).not.toContain('data-zk="models-tabs"')
  })
})
