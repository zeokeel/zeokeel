import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ApiClient } from '@zeokeel/api-client'
import { RendererProvider, type UiManifest } from '@zeokeel/renderer'
import { App } from 'antd'
import { Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ViewRoute } from './AppPages.tsx'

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
  },
}

describe('ViewRoute', () => {
  it('type = dashboard 的视图渲染仪表盘（第 12.3.2 节）', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['manifest', 'crm'], m)
    qc.setQueryData(['capabilities', 'crm'], new Set<string>())
    const client = { call: async () => ({ items: [] }), capabilities: async () => [] } as unknown as ApiClient
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={client}>
          <App>
            <Routes>
              <Route path="/apps/:app/views/:view" element={<ViewRoute />} />
            </Routes>
          </App>
        </RendererProvider>
      </QueryClientProvider>,
      'zh-CN',
      '/apps/crm/views/sales',
    )
    expect(html).toContain('销售概览')
    expect(html).toContain('data-widget="metric"')
  })
})
