import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { MemorySavedNote } from './MemorySavedNote.tsx'
import type { ChatEntry } from './personalAssistant.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const wrap = (node: ReactNode) => (
  <QueryClientProvider client={new QueryClient()}>
    <RendererProvider client={never}>
      <App>{node}</App>
    </RendererProvider>
  </QueryClientProvider>
)
const entry = (memory: ChatEntry['memory']): ChatEntry => ({ id: 'e', kind: 'tool', taskId: 't', memory }) as ChatEntry

describe('对话中的记忆提示（ADR-258、344、345）', () => {
  it('已记住：内容 + 撤销 + 管理', async () => {
    const html = await renderHtml(
      wrap(<MemorySavedNote entry={entry({ op: 'saved', id: 'm1', content: '我负责华东区' })} />),
    )
    expect(html).toContain('已记住：我负责华东区')
    expect(html).toContain('data-action="chat-memory-undo"')
    expect(html).toContain('管理')
    expect(html).toContain('href="/assistant/memory"')
  })
  it('已更新：新内容 + 原来的内容 + 撤销（恢复）', async () => {
    const html = await renderHtml(
      wrap(
        <MemorySavedNote
          entry={entry({ op: 'updated', id: 'm1', content: '我负责华南区', previous: '我负责华东区' })}
        />,
      ),
    )
    expect(html).toContain('已更新记忆：我负责华南区')
    expect(html).toContain('原来是：我负责华东区')
    expect(html).toContain('data-state="updated"')
    expect(html).toContain('data-action="chat-memory-undo"')
  })
})
