import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ApiClient } from '@zeokeel/api-client'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { listMoreKeys } from './ListMoreMenu.tsx'
import type { UiManifest } from './manifest.ts'
import { ObjectDetailPage, ObjectListPage, RendererProvider } from './pages.tsx'
import { render } from './testing.tsx'

const manifest = {
  objects: {
    customer: {
      title: '客户',
      titleField: 'name',
      schema: { type: 'object', properties: { name: { type: 'string', title: '客户名称' } } },
    },
  },
} as unknown as UiManifest

const client = {
  call: async () => ({ items: [], hasMore: false }),
  capabilities: async () => [],
} as unknown as ApiClient

function wrap(node: ReactNode, caps: string[]) {
  const qc = new QueryClient()
  qc.setQueryData(['manifest', 'crm'], manifest)
  qc.setQueryData(['capabilities', 'crm'], new Set(caps))
  qc.setQueryData(['get', 'crm', 'customer', 'r1'], { id: 'r1', row_version: 2, name: '甲公司' })
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={client}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}

describe('详情页 "更多"：更换负责人与删除（ADR-115、116）', () => {
  it('有 assign 或 delete 能力时显示 "更多"', async () => {
    const html = await render(
      wrap(<ObjectDetailPage app="crm" object="customer" id="r1" />, ['crm.customer.get', 'crm.customer.assign']),
    )
    expect(html).toContain('data-action="record-more"')
    expect(html).toContain('甲公司')
  })
  it('都没有时不显示', async () => {
    const html = await render(wrap(<ObjectDetailPage app="crm" object="customer" id="r1" />, ['crm.customer.get']))
    expect(html).not.toContain('data-action="record-more"')
  })
})

describe('列表页 "最近删除"（ADR-116）', () => {
  it('同时能删除与恢复时显示（在页头 "更多" 菜单中，ADR-140）', async () => {
    const html = await render(
      wrap(<ObjectListPage app="crm" object="customer" />, [
        'crm.customer.query',
        'crm.customer.delete',
        'crm.customer.restore',
      ]),
    )
    expect(html).toContain('data-action="list-more"')
    expect(listMoreKeys({ canImport: false, canExport: false, canRecover: true })).toEqual(['recently-deleted'])
  })
  it('只能删除、不能恢复时不显示', async () => {
    const html = await render(
      wrap(<ObjectListPage app="crm" object="customer" />, ['crm.customer.query', 'crm.customer.delete']),
    )
    expect(html).not.toContain('data-action="list-more"')
  })
})
