import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { RendererProvider } from './context.tsx'
import type { UiManifest } from './manifest.ts'
import { RelatedSection } from './pages.tsx'
import { render } from './testing.tsx'

const m = {
  objects: {
    customer: {
      title: '客户',
      titleField: 'name',
      schema: { type: 'object', properties: { name: { type: 'string', title: '名称' } } },
      relations: { contacts: { object: 'contact', field: 'customer', title: '联系人' } },
    },
    contact: {
      title: '联系人',
      titleField: 'name',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '姓名' },
          customer: {
            type: 'string',
            format: 'uuid',
            title: '客户',
            'x-zeokeel-type': 'ref',
            'x-zeokeel-ref': 'customer',
          },
        },
      },
    },
  },
} as unknown as UiManifest
const client = { call: async () => ({ items: [] }), capabilities: async () => [] } as unknown as ApiClient

const renderSection = (onCreate?: () => void) =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={client}>
        <RelatedSection
          app="crm"
          m={m}
          relation="contacts"
          parent="customer"
          id="r1"
          {...(onCreate ? { onCreate } : {})}
        />
      </RendererProvider>
    </QueryClientProvider>,
  )

describe('详情页关联区块（走查 G8）', () => {
  it('可新建关联记录时显示 "新建联系人"', async () => {
    const html = await renderSection(() => {})
    expect(html).toContain('data-action="related-create"')
    expect(html).toContain('新建联系人')
  })
  it('没有新建权限（未传 onCreate）时不显示', async () => {
    expect(await renderSection()).not.toContain('related-create')
  })
})
