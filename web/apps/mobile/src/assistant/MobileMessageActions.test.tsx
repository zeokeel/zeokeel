import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentTaskEvent, assistantThread, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileAnswerActions } from './MobileMessageActions.tsx'

// 手机端回答操作栏（第 21.3.4.5 节，ADR-331）：与桌面共用 MessageActionBar
const { appendUserMessage, applyAgentEvent, initialConversationState } = assistantThread
const ev = (seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId: 't1',
  seq,
  at: `2026-12-16T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})

const wrap = (node: ReactNode) => (
  <QueryClientProvider client={new QueryClient()}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

describe('MobileAnswerActions', () => {
  it('完成的最后一轮：复制、重新生成、赞踩与用时', async () => {
    const chat = [ev(1, 'assistant_message', { seq: 1, text: '答' }), ev(6, 'state_change', { to: 'done' })].reduce(
      applyAgentEvent,
      appendUserMessage(initialConversationState(), 't1', '问'),
    )
    const entry = chat.entries.find((e) => e.kind === 'assistant')
    const html = await renderHtml(
      wrap(<MobileAnswerActions conversationId="c1" chat={chat} entry={entry as never} resend={async () => {}} />),
    )
    for (const a of ['msg-copy', 'msg-regenerate', 'msg-up', 'msg-down']) expect(html).toContain(`data-action="${a}"`)
    expect(html).toContain('共 5 秒') // N6（ADR-374）：任务总时长
  })
  it('停止时还没有回答：挂在 "已停止" 下，有继续（U5，ADR-367）', async () => {
    const chat = [ev(1, 'state_change', { to: 'running' }), ev(3, 'state_change', { to: 'cancelled' })].reduce(
      applyAgentEvent,
      appendUserMessage(initialConversationState(), 't1', '问'),
    )
    const entry = chat.entries.find((e) => e.kind === 'notice' && e.noticeCode === 'cancelled')
    const html = await renderHtml(
      wrap(
        <MobileAnswerActions
          conversationId="c1"
          chat={chat}
          entry={entry as never}
          resend={async () => {}}
          send={() => {}}
        />,
      ),
    )
    expect(html).toContain('data-action="msg-continue"')
    expect(html).toContain('data-action="msg-regenerate"')
  })
  it('进行中的回答没有操作栏', async () => {
    const chat = [ev(1, 'assistant_delta', { turnSeq: 1, delta: '答' })].reduce(
      applyAgentEvent,
      appendUserMessage(initialConversationState(), 't1', '问'),
    )
    const entry = chat.entries.find((e) => e.kind === 'assistant')
    const html = await renderHtml(
      wrap(<MobileAnswerActions conversationId="c1" chat={chat} entry={entry as never} resend={async () => {}} />),
    )
    expect(html).not.toContain('message-actions')
  })
})
