import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ApiClient } from '@zeokeel/api-client'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { BulkToolbar } from './BulkToolbar.tsx'
import type { UiManifest } from './manifest.ts'
import { ObjectListPage, RendererProvider } from './pages.tsx'
import { render } from './testing.tsx'

const manifest: UiManifest = {
  objects: {
    opp: {
      title: '商机',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称', 'x-zeokeel-access': 'write' },
          stage: { type: 'string', title: '阶段', enum: ['a', 'b'], 'x-zeokeel-access': 'write' },
        },
      },
    },
  },
}

const client = {
  call: async () => ({ items: [], hasMore: false }),
  capabilities: async () => [],
} as unknown as ApiClient

function wrap(node: ReactNode, caps: string[]) {
  const qc = new QueryClient()
  qc.setQueryData(['manifest', 'crm'], manifest)
  qc.setQueryData(['capabilities', 'crm'], new Set(caps))
  qc.setQueryData(['query', 'crm', 'opp', 'default', undefined, [], ['name', 'stage'], 50], {
    pages: [{ items: [{ id: 'r1', name: '甲', stage: 'a' }], hasMore: false }],
    pageParams: [undefined],
  })
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={client}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}

describe('BulkToolbar', () => {
  it('显示已选条数、动作与取消选择；危险动作带 danger', async () => {
    const html = await render(
      <BulkToolbar
        count={3}
        onClear={() => {}}
        actions={[
          { key: 'bulk-update', label: '批量修改', onClick: () => {} },
          { key: 'bulk-delete', label: '批量删除', danger: true, onClick: () => {} },
          { key: 'bulk-transition', label: '批量流转', items: [{ key: 'win', label: '赢单', onClick: () => {} }] },
        ]}
      >
        <span>自定义动作</span>
      </BulkToolbar>,
    )
    expect(html).toContain('role="toolbar"')
    expect(html).toContain('已选 3 条')
    expect(html).toContain('data-bulk-action="bulk-update"')
    expect(html).toContain('data-bulk-action="bulk-transition"')
    expect(html).toMatch(
      /ant-btn-dangerous[^>]*data-bulk-action="bulk-delete"|data-bulk-action="bulk-delete"[^>]*ant-btn-dangerous/,
    )
    expect(html).toContain('自定义动作')
    expect(html).toContain('取消选择')
  })

  it('没有选中时不渲染', async () => {
    expect(await render(<BulkToolbar count={0} onClear={() => {}} actions={[]} />)).not.toContain('role="toolbar"')
  })
})

describe('列表页的导入、导出与批量选择', () => {
  it('有 import（及 file.upload）与 export 能力时页头显示 "更多"（导入、导出在其中，ADR-140）；有批量能力时首列为选择框', async () => {
    const html = await render(
      wrap(<ObjectListPage app="crm" object="opp" />, [
        'crm.opp.import',
        'crm.file.upload',
        'crm.opp.export',
        'crm.opp.bulk_delete',
      ]),
    )
    expect(html).toContain('data-action="list-more"')
    expect(html).toContain('ant-table-selection-column')
  })

  it('没有能力时不显示导入、导出，也没有选择框', async () => {
    const html = await render(wrap(<ObjectListPage app="crm" object="opp" />, ['crm.opp.import']))
    expect(html).not.toContain('data-action="list-more"')
    expect(html).not.toContain('ant-table-selection-column')
  })
})
