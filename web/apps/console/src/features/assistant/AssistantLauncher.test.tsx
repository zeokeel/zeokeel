import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AssistantExamples, AssistantLauncher } from './AssistantLauncher.tsx'

function wrap(node: ReactNode) {
  const qc = new QueryClient()
  qc.setQueryData(['capabilities', 'crm'], new Set(['crm.assistant.chat']))
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={createApiClient({ transport: async () => new Response('{}') })}>
        {node}
      </RendererProvider>
    </QueryClientProvider>,
  )
}

describe('AI 助手入口', () => {
  it('悬浮按钮有可读名称（不只是图标 + tooltip）', async () => {
    const html = await wrap(<AssistantLauncher app="crm" />)
    expect(html).toContain('ant-float-btn')
    expect(html).toContain('aria-label="AI 助手"')
  })

  it('placement="header"：停靠在页面操作栏的普通按钮（不悬浮、不遮挡页面按钮），带文字与展开状态', async () => {
    const html = await wrap(<AssistantLauncher app="crm" placement="header" />)
    expect(html).not.toContain('ant-float-btn')
    expect(html).toContain('data-action="open-assistant"')
    expect(html).toContain('aria-expanded="false"')
    expect(html).toContain('AI 助手')
  })
})

describe('空对话的示例提问', () => {
  it('给出 4 个可点击的示例（芯片按钮）', async () => {
    const html = await renderHtml(<AssistantExamples onPick={() => {}} />)
    expect(html).toContain('试试这样说')
    expect(html.match(/class="zk-chip"/g)).toHaveLength(4)
  })
})
