import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../shared/testing.tsx'
import { AssistantSlot } from './AssistantSlot.tsx'

async function render(caps: string[]) {
  const qc = new QueryClient()
  qc.setQueryData(['capabilities', 'crm'], new Set(caps))
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={createApiClient({ transport: async () => new Response('{}') })}>
        <AssistantSlot app="crm" />
      </RendererProvider>
    </QueryClientProvider>,
  )
}

describe('应用框架中的 AI 助手入口（第 12.2 节、第 14 章）', () => {
  it('<app>.assistant.chat 可调用时显示助手按钮', async () => {
    expect(await render(['crm.assistant.chat'])).toContain('ant-float-btn')
  })

  it('不可调用时不显示', async () => {
    expect(await render(['crm.customer.query'])).not.toContain('ant-float-btn')
  })
})
