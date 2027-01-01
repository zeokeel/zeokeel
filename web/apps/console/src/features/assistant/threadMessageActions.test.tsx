import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentTaskEvent, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { MessageActionsHost } from './MessageActions.tsx'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  initialConversationState,
} from './personalAssistant.ts'
import { ThreadEntries } from './ThreadView.tsx'

// 回答操作栏与编辑重发在对话中的挂载（第 21.3.4.5 节，ADR-331、332）
const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const ev = (taskId: string, seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId,
  seq,
  at: `2026-12-16T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})
const run = (s: ConversationState, events: AgentTaskEvent[]) => events.reduce(applyAgentEvent, s)

const wrap = (node: ReactNode) =>
  renderHtml(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>,
  )

function render(chat: ConversationState) {
  return wrap(
    <MessageActionsHost conversationId="c1" chat={chat} resend={async () => {}}>
      {(messageActions) => (
        <ThreadEntries chat={chat} onAnswered={() => {}} onRetry={() => {}} messageActions={messageActions} />
      )}
    </MessageActionsHost>,
  )
}

describe('停止后的操作栏与继续（U5，ADR-367）', () => {
  it('停止时还没有回答：在 "已停止" 下面有继续与重新生成', async () => {
    let s = appendUserMessage(initialConversationState(), 't1', '写一篇长文')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'running' }),
      ev('t1', 2, 'tool_started', { callId: 'c1', capabilityId: 'memory_search', title: '查找记忆' }),
      ev('t1', 3, 'tool_result', { callId: 'c1', capabilityId: 'memory_search', ok: true }),
      ev('t1', 5, 'state_change', { to: 'cancelled' }),
    ])
    const html = await wrap(
      <MessageActionsHost conversationId="c1" chat={s} resend={async () => {}} send={() => {}}>
        {(messageActions) => (
          <ThreadEntries chat={s} onAnswered={() => {}} onRetry={() => {}} messageActions={messageActions} />
        )}
      </MessageActionsHost>,
    )
    expect(html).toContain('已停止')
    expect(html).toContain('data-zk="message-actions"')
    expect(html).toContain('data-action="msg-continue"')
    expect(html).toContain('data-action="msg-regenerate"')
    expect(html.indexOf('已停止')).toBeLessThan(html.indexOf('msg-continue'))
  })
  it('没有提供发送时不显示继续', async () => {
    let s = appendUserMessage(initialConversationState(), 't1', '写一篇长文')
    s = run(s, [ev('t1', 1, 'state_change', { to: 'running' }), ev('t1', 5, 'state_change', { to: 'cancelled' })])
    const html = await render(s)
    expect(html).toContain('data-zk="message-actions"')
    expect(html).not.toContain('msg-continue')
  })
})

describe('对话中的回答操作栏', () => {
  it('完成的任务：回答下方有操作栏（含重新生成与用时），员工消息可复制与编辑', async () => {
    let s = appendUserMessage(initialConversationState(), 't1', '统计合同')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'running' }),
      ev('t1', 2, 'assistant_message', { seq: 1, text: '共 **12** 份' }),
      ev('t1', 21, 'state_change', { to: 'done' }),
    ])
    const html = await render(s)
    expect(html).toContain('data-zk="message-actions"')
    expect(html).toContain('data-action="msg-regenerate"')
    expect(html).toContain('共 20 秒') // N6（ADR-374）：任务总时长
    expect(html).toContain('data-action="msg-edit"')
    expect(html).toContain('data-action="msg-user-copy"')
  })
  it('只有工具调用、没有文字的空结果也显示操作栏（可重新生成）', async () => {
    let s = appendUserMessage(initialConversationState(), 't1', '查一下')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'running' }),
      ev('t1', 2, 'tool_started', { callId: 'c1', capabilityId: 'crm.customer.list', title: '查询客户' }),
      ev('t1', 3, 'tool_result', { callId: 'c1', capabilityId: 'crm.customer.list', ok: true }),
      ev('t1', 4, 'state_change', { to: 'done' }),
    ])
    const html = await render(s)
    expect(html).toContain('data-zk="message-actions"')
    expect(html).toContain('data-action="msg-regenerate"')
  })
  it('进行中的任务：没有操作栏，员工消息不能编辑', async () => {
    let s = appendUserMessage(initialConversationState(), 't1', '统计合同')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'running' }),
      ev('t1', 2, 'assistant_delta', { turnSeq: 1, delta: '共' }),
    ])
    const html = await render(s)
    expect(html).not.toContain('data-zk="message-actions"')
    expect(html).not.toContain('data-action="msg-edit"')
    expect(html).toContain('data-action="msg-user-copy"')
  })
  it('较早的一轮没有重新生成', async () => {
    let s = appendUserMessage(initialConversationState(), 't1', '一')
    s = run(s, [
      ev('t1', 1, 'assistant_message', { seq: 1, text: '答一' }),
      ev('t1', 2, 'state_change', { to: 'done' }),
    ])
    s = appendUserMessage(s, 't2', '二')
    s = run(s, [
      ev('t2', 1, 'assistant_message', { seq: 1, text: '答二' }),
      ev('t2', 2, 'state_change', { to: 'done' }),
    ])
    const html = await render(s)
    expect(html.match(/data-zk="message-actions"/g)?.length).toBe(2)
    expect(html.match(/data-action="msg-regenerate"/g)?.length).toBe(1)
  })
  it('不传 messageActions 时与以前一致', async () => {
    let s = appendUserMessage(initialConversationState(), 't1', '一')
    s = run(s, [
      ev('t1', 1, 'assistant_message', { seq: 1, text: '答一' }),
      ev('t1', 2, 'state_change', { to: 'done' }),
    ])
    const html = await wrap(<ThreadEntries chat={s} onAnswered={() => {}} />)
    expect(html).not.toContain('message-actions')
  })
})
