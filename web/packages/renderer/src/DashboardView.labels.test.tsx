import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { RendererProvider } from './context.tsx'
import { DashboardView } from './DashboardView.tsx'
import type { UiManifest, ViewDef } from './manifest.ts'
import { render } from './testing.tsx'

const DEPT = '01a264b5-4e09-71f2-856e-34e2d83a0c3a'
const manifest: UiManifest = {
  objects: {
    asset: {
      title: '资产',
      schema: {
        type: 'object',
        properties: {
          dept: { type: 'string', format: 'uuid', title: '使用部门', 'x-zeokeel-type': 'department' },
        },
      },
    },
  },
}
const aggregate = { groupBy: ['dept'], metrics: [{ fn: 'count', as: 'n' }] }
const view: ViewDef = {
  title: '资产统计',
  spec: {
    object: 'asset',
    type: 'dashboard',
    dashboard: { widgets: [{ type: 'table', title: '各部门资产', aggregate }] },
  },
} as ViewDef
const client = { call: async () => ({ items: [] }), capabilities: async () => [] } as unknown as ApiClient

describe('DashboardView：人员、部门分组显示名称（第 7.4 节：分组值为 ID，由界面解析显示名）', () => {
  it('表格中的部门列显示部门名称而不是 UUID', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['aggregate', 'crm', 'asset', aggregate], { items: [{ dept: DEPT, n: 20 }] })
    qc.setQueryData(['entity-names', [], [DEPT]], new Map([[DEPT, '综合管理部']]))
    const html = await render(
      <QueryClientProvider client={qc}>
        <RendererProvider client={client}>
          <DashboardView app="crm" view={view} m={manifest} />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('综合管理部')
    expect(html).not.toContain(DEPT)
  })
})
