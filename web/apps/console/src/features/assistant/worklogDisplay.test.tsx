import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentMemoryItem, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { MemoryRow } from './AssistantMemoryPage.tsx'

// 工作日志显示（U7，ADR-367）：旧日志里的 Markdown 原文显示为文字
const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const wrap = (node: ReactNode) => (
  <QueryClientProvider client={new QueryClient()}>
    <RendererProvider client={never}>
      <App>{node}</App>
    </RendererProvider>
  </QueryClientProvider>
)

describe('工作日志的回答显示为文字（U7）', () => {
  it('不显示 ## | ** 等 Markdown 记号', async () => {
    const item = {
      id: 'm1',
      kind: 'daily',
      day: '2026-12-16',
      content:
        '00:46 水果 → ## 水果对比 | 名称 | 颜色 | | --- | --- | | 苹果 | 红色 |\n05:07 质数 → **结论：** 共 25 个',
      source: 'conversation',
      createdAt: '2026-12-16T00:46:00Z',
      updatedAt: '2026-12-16T05:07:00Z',
    } as unknown as AgentMemoryItem
    const html = await renderHtml(wrap(<MemoryRow item={item} onChanged={() => {}} />))
    const body = /data-zk="assistant-memory-content"[^>]*>([^<]*)</.exec(html)?.[1] ?? ''
    expect(body).toContain('水果对比 名称 颜色 苹果 红色')
    expect(body).toContain('结论： 共 25 个')
    for (const bad of ['##', '|', '**']) expect(body).not.toContain(bad)
  })
})
