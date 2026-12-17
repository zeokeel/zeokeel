import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AddMemory } from './AssistantMemoryPage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const wrap = (node: ReactNode) => (
  <QueryClientProvider client={new QueryClient()}>
    <RendererProvider client={never}>
      <App>{node}</App>
    </RendererProvider>
  </QueryClientProvider>
)

describe('记忆 "记一件事"（B10，ADR-369）', () => {
  it('字数计数放在操作行左侧，不用浮在输入框下方、会压到按钮上的 antd 计数', async () => {
    const html = await renderHtml(wrap(<AddMemory onDone={() => {}} />))
    expect(html).not.toContain('ant-input-data-count')
    const row = /data-zk="assistant-memory-add-actions"(.*)$/s.exec(html)?.[1] ?? ''
    expect(row).toContain('data-zk="assistant-memory-count"')
    expect(row).toContain('0 / 500')
    // 计数在按钮之前（左侧），按钮靠右
    expect(row.indexOf('0 / 500')).toBeLessThan(row.indexOf('data-action="assistant-memory-add-save"'))
  })
})
