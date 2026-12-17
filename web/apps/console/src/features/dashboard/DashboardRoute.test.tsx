import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider, type UiManifest } from '@zeokeel/renderer'
import { Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { DashboardRoute, isDashboardView } from './DashboardRoute.tsx'

const m: UiManifest = {
  objects: { opp: { schema: { type: 'object' } } },
  views: {
    sales: {
      title: '销售概览',
      spec: {
        object: 'opp',
        type: 'dashboard',
        dashboard: {
          widgets: [{ type: 'metric', title: '商机数', aggregate: { metrics: [{ fn: 'count', as: 'n' }] } }],
        },
      },
    },
    list: { spec: { object: 'opp', type: 'table' } },
  },
}

describe('isDashboardView', () => {
  it('只有 type = dashboard 的视图为真', () => {
    expect(isDashboardView(m, 'sales')).toBe(true)
    expect(isDashboardView(m, 'list')).toBe(false)
    expect(isDashboardView(m, 'nope')).toBe(false)
    expect(isDashboardView(undefined, 'sales')).toBe(false)
  })
})

describe('DashboardRoute', () => {
  it('按路由参数渲染仪表盘：标题与各 widget（manifest 已缓存）', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['manifest', 'crm'], m)
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={createApiClient({ transport: async () => new Response('{}') })}>
          <Routes>
            <Route path="/apps/:app/views/:view" element={<DashboardRoute />} />
          </Routes>
        </RendererProvider>
      </QueryClientProvider>,
      'zh-CN',
      '/apps/crm/views/sales',
    )
    expect(html).toContain('销售概览')
    expect(html).toContain('商机数')
    expect(html).toContain('data-widget="metric"')
  })
})
