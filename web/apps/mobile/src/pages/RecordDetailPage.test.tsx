import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider, type UiManifest } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { RelatedSection } from './RecordDetailPage.tsx'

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

describe('移动端详情的关联区块（走查 G9）', () => {
  it('没有关联记录时显示空状态文字，不是空白', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['related', 'crm', 'customer', 'contacts', 'r1'], { items: [], hasMore: false })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={createApiClient()}>
          <RelatedSection
            app="crm"
            m={m}
            parent="customer"
            relation="contacts"
            id="r1"
            title="关联"
            picker={undefined}
          />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('联系人')
    expect(html).toContain('还没有关联记录')
  })
})
