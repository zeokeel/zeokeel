import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { InboundPage } from './InboundPage.tsx'
import { RolesPage } from './RolesPage.tsx'
import { SecretsPage } from './SecretsPage.tsx'
import { TrashPage } from './TrashPage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

async function renderPage(
  node: React.ReactNode,
  routePath: string,
  path: string,
  seed: Array<[readonly unknown[], unknown]> = [],
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  for (const [k, v] of seed) qc.setQueryData(k, v)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <Routes>
          <Route path={routePath} element={node} />
        </Routes>
      </RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    path,
  )
}

const header = (html: string, title: string) =>
  new RegExp(`data-zk="page-header"[\\s\\S]*?<h1[^>]*>${title}</h1>`).test(html)

describe('构建工作室页面：卡片外的 PageHeader 页面大标题（ADR-140）', () => {
  it('角色与权限（/studio/:app/roles）', async () => {
    const html = await renderPage(<RolesPage />, '/studio/:app/roles', '/studio/crm/roles')
    expect(html).toContain('data-page="studio-roles"')
    expect(header(html, '角色与权限')).toBe(true)
    expect((html.match(/data-zk="page-header"/g) ?? []).length).toBe(1)
    // 卡片内小标题保留为区块名
    expect(html).toContain('角色与成员')
  })

  it('密钥（/studio/:app/settings/secrets）：页面标题「密钥」，卡片头只留一个主色实心按钮', async () => {
    const html = await renderPage(<SecretsPage />, '/studio/:app/settings/secrets', '/studio/crm/settings/secrets', [
      [['crm', 'secret.list'], { items: [] }],
    ])
    expect(html).toContain('data-page="studio-secrets"')
    expect(header(html, '密钥')).toBe(true)
    expect((html.match(/data-zk="page-header"/g) ?? []).length).toBe(1)
    // 空状态不再重复实心「设置密钥」按钮（只保留卡片头右上的主按钮）
    expect(html).not.toContain('data-action="empty-set-secret"')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
    expect(html).toContain('还没有密钥')
  })

  it('入站接口（/studio/:app/settings/inbound）', async () => {
    const html = await renderPage(<InboundPage />, '/studio/:app/settings/inbound', '/studio/crm/settings/inbound', [
      [['crm', 'inbound.list'], { items: [] }],
    ])
    expect(html).toContain('data-page="studio-inbound"')
    expect(header(html, '入站接口')).toBe(true)
    expect((html.match(/data-zk="page-header"/g) ?? []).length).toBe(1)
  })

  it('回收站（/studio/:app/advanced/trash）', async () => {
    const html = await renderPage(<TrashPage />, '/studio/:app/advanced/trash', '/studio/crm/advanced/trash', [
      [['crm', 'trash.list', 'trashed'], { items: [] }],
    ])
    expect(html).toContain('data-page="studio-trash"')
    expect(header(html, '回收站')).toBe(true)
    expect((html.match(/data-zk="page-header"/g) ?? []).length).toBe(1)
    expect(html).toContain('回收站是空的')
  })
})
