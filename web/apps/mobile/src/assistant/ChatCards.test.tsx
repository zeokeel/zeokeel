import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileFormCard, MobileStepCard } from './ChatCards.tsx'

// 手机端对话卡片（ADR-278，简化布局）。
const wrap = (qc: QueryClient, node: ReactNode) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

const manifest = {
  app: { key: 'crm', title: '客户关系管理', branding: { title: '客户关系管理' } },
  objects: {
    customer: {
      title: '客户',
      titleField: 'name',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称' },
          city: { type: 'string', title: '城市' },
          phone: { type: 'string', title: '电话' },
          memo: { type: 'string', title: '备注' },
        },
      },
    },
  },
}

describe('MobileStepCard', () => {
  it('记录卡片：应用 · 对象、标题、2 个字段、打开', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['manifest', 'crm'], manifest)
    qc.setQueryData(['chat-card-record', 'crm', 'customer', 'r1', []], {
      id: 'r1',
      name: '华东建设',
      city: '上海',
      phone: '021-1',
      memo: '第三个字段不显示',
    })
    const html = await renderHtml(
      wrap(
        qc,
        <MobileStepCard
          entry={{
            id: 'tool:t1:c1',
            kind: 'tool',
            taskId: 't1',
            toolStatus: 'ok',
            card: { type: 'record', app: 'crm', object: 'customer', recordId: 'r1' },
          }}
        />,
      ),
    )
    expect(html).toContain('客户关系管理 · 客户')
    expect(html).toContain('华东建设')
    expect(html).toContain('城市：上海')
    expect(html).not.toContain('第三个字段不显示')
    expect(html).toContain('data-action="m-card-open"')
  })

  it('失败步骤不出卡片', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <MobileStepCard
          entry={{
            id: 'x',
            kind: 'tool',
            taskId: 't1',
            toolStatus: 'error',
            card: { type: 'record', app: 'crm', object: 'customer', recordId: 'r1' },
          }}
        />,
      ),
    )
    expect(html).toBe('')
  })
})

describe('MobileFormCard', () => {
  it('单列表单：标题、字段、提交与不填了', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <MobileFormCard
          entry={{
            id: 'question:t1:c1',
            kind: 'question',
            taskId: 't1',
            form: {
              id: 'form_1_1',
              title: '补充客户信息',
              schema: { type: 'object', properties: { name: { type: 'string', title: '名称' } } },
            },
          }}
          onAnswered={() => {}}
        />,
      ),
    )
    expect(html).toContain('补充客户信息')
    expect(html).toContain('名称')
    expect(html).toContain('data-action="m-form-submit"')
    expect(html).toContain('不填了')
  })
})
