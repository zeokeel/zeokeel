import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { RendererProvider } from './context.tsx'
import { DashboardGrid, DashboardView, DashboardWidgetCard } from './DashboardView.tsx'
import type { UiManifest, ViewDef } from './manifest.ts'
import { render } from './testing.tsx'

const manifest: UiManifest = {
  objects: {
    asset: {
      title: '资产',
      schema: {
        type: 'object',
        properties: {
          status: {
            type: 'string',
            title: '状态',
            oneOf: [
              { const: 'idle', title: '闲置' },
              { const: 'scrapped', title: '已报废' },
            ],
          },
        },
      },
    },
  },
}
const byStatus = { groupBy: ['status'], metrics: [{ fn: 'count', as: 'n' }] }
const client = { call: async () => ({ items: [] }), capabilities: async () => [] } as unknown as ApiClient

const renderView = (view: ViewDef) =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={client}>
        <DashboardView app="asset" view={view} m={manifest} />
      </RendererProvider>
    </QueryClientProvider>,
  )

describe('DashboardView：统计范围说明', () => {
  it('视图有过滤条件时，标题下说明统计范围（例如已报废资产不计入）', async () => {
    const html = await renderView({
      title: '资产价值',
      spec: {
        object: 'asset',
        type: 'dashboard',
        filter: { field: 'status', op: 'ne', value: 'scrapped' },
        dashboard: { widgets: [{ type: 'pie', title: '资产状态分布', aggregate: byStatus }] },
      },
    } as ViewDef)
    expect(html).toContain('资产价值')
    expect(html).toContain('data-zk="page-header"')
    expect(html).toContain('统计范围：状态 不等于 已报废')
  })
  it('没有过滤条件时不显示说明', async () => {
    const html = await renderView({
      title: '资产价值',
      spec: { object: 'asset', type: 'dashboard', dashboard: { widgets: [] } },
    } as ViewDef)
    expect(html).not.toContain('统计范围')
  })
})

describe('DashboardGrid：整行铺满', () => {
  it('3 个指标卡各占 1/3，最后单个图表占整行', async () => {
    const html = await render(
      <DashboardGrid
        widgets={[
          { type: 'metric', title: 'A', aggregate: byStatus },
          { type: 'metric', title: 'B', aggregate: byStatus },
          { type: 'metric', title: 'C', aggregate: byStatus },
          { type: 'line', title: 'L', aggregate: byStatus },
        ]}
      >
        {(w) => <span>{w.title}</span>}
      </DashboardGrid>,
    )
    expect(html.match(/ant-col-lg-8/g)).toHaveLength(3)
    expect(html).toContain('ant-col-lg-24')
    expect(html).not.toContain('ant-col-lg-6')
  })
  it('没有组件时使用 EmptyState（不只显示 "暂无数据"）', async () => {
    const html = await render(<DashboardGrid widgets={[]}>{() => null}</DashboardGrid>)
    expect(html).toContain('data-zk="empty"')
  })
})

describe('DashboardWidgetCard：无数据', () => {
  it('图表无数据时显示 EmptyState，文案说明统计范围内没有记录', async () => {
    const html = await render(
      <DashboardWidgetCard
        schema={manifest.objects.asset?.schema ?? { type: 'object' }}
        widget={{ type: 'bar', title: 'T', aggregate: byStatus }}
        result={{ items: [] }}
      />,
    )
    expect(html).toContain('data-zk="empty"')
    expect(html).not.toContain('暂无数据')
  })
})
