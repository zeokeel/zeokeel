import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { AppsPage } from './AppsPage.tsx'

const app = (key: string, name: string, updatedAt: string) => ({
  key,
  name,
  status: 'active',
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt,
})

describe('AppsPage（/m 我的应用）', () => {
  it('与控制台工作台一致：按最近使用排序——最近访问与最近更新中较晚者在前（第 12.11.2 节）', async () => {
    const qc = new QueryClient()
    qc.setQueryData(
      ['platform.app.list'],
      [
        app('alpha', '应用甲', '2026-02-01T00:00:00Z'),
        app('bravo', '应用乙', '2026-03-01T00:00:00Z'),
        app('zvisit', '访客登记', '2026-12-01T00:00:00Z'),
      ],
    )
    qc.setQueryData(['platform.ui.preferences.get'], {
      recent: [{ app: 'alpha', env: 'prod', title: '应用甲', at: '2026-04-01T00:00:00Z' }],
    })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={createApiClient()}>
          <AppsPage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    const pos = ['访客登记', '应用甲', '应用乙'].map((n) => html.indexOf(n))
    expect(pos.every((p) => p >= 0)).toBe(true)
    expect(pos).toEqual([...pos].sort((a, b) => a - b))
  })

  it('每个应用带应用图标（与桌面工作台一致：Logo，或图标 / 首字 + 品牌色底块）与说明', async () => {
    const qc = new QueryClient()
    qc.setQueryData(
      ['platform.app.list'],
      [
        { ...app('crm', '客户管理', '2026-02-01T00:00:00Z'), description: '跟进客户与商机' },
        {
          ...app('asset', '固定资产', '2026-03-01T00:00:00Z'),
          branding: { title: '固定资产', icon: 'nope', primaryColor: '#0E7C66' },
        },
      ],
    )
    qc.setQueryData(['platform.ui.preferences.get'], {})
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={createApiClient()}>
          <AppsPage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html.match(/data-app-key="/g)).toHaveLength(2)
    expect(html.match(/data-zk="app-icon"/g)).toHaveLength(2)
    expect(html).toContain('background:#0E7C66')
    expect(html).toContain('跟进客户与商机')
  })
})
