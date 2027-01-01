import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentTaskEvent, assistantThread, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import {
  MobileAssistantAnswer,
  MobileJumpToBottom,
  MobileStopButton,
  MobileStreamStatus,
  stoppedAnswerShown,
} from './MobileStream.tsx'

// 手机端流式呈现（第 21.3.4.2 节，ADR-323～325，修 B5）
const { appendUserMessage, applyAgentEvent, initialConversationState } = assistantThread
const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const wrap = (node: ReactNode) =>
  renderHtml(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>,
  )
const ev = (seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId: 't1',
  seq,
  at: `2026-12-16T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})
const chat = (events: AgentTaskEvent[]) =>
  events.reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '分析合同'))
const answer = (events: AgentTaskEvent[]) => {
  const e = chat(events).entries.find((x) => x.kind === 'assistant')
  if (!e) throw new Error('没有回复条目')
  return e
}

describe('手机端回复', () => {
  it('输出中带闪烁光标；停止后标注 "已停止"', async () => {
    const running = await wrap(
      <MobileAssistantAnswer
        entry={answer([ev(1, 'state_change', { to: 'running' }), ev(2, 'assistant_delta', { seq: 1, text: '正在' })])}
      />,
    )
    expect(running).toContain('m-stream-caret')
    const stopped = await wrap(
      <MobileAssistantAnswer
        entry={answer([
          ev(1, 'state_change', { to: 'running' }),
          ev(2, 'assistant_delta', { seq: 1, text: '正在' }),
          ev(3, 'state_change', { to: 'cancelled' }),
        ])}
      />,
    )
    expect(stopped).not.toContain('m-stream-caret')
    expect(stopped).toMatch(/data-zk="m-chat-stopped"[^>]*>已停止/)
  })
  it('回复引用在回答顶部显示来源数量与链接', async () => {
    const html = await wrap(
      <MobileAssistantAnswer
        entry={answer([
          ev(2, 'assistant_message', {
            seq: 1,
            text: '晴',
            citations: [
              { title: '上海天气', url: 'https://w.example/sh' },
              { title: 'b.example', url: 'https://b.example/t' },
            ],
          }),
        ])}
      />,
    )
    expect(html).toContain('data-zk="m-chat-citations"')
    expect(html).toContain('有 2 个来源')
    expect(html).toContain('href="https://w.example/sh"')
    expect(html.indexOf('m-chat-citations')).toBeLessThan(html.indexOf('class="m-bubble"'))
  })
  it('思考过程：结束后折叠为 "已思考 N 秒"', async () => {
    const html = await wrap(
      <MobileAssistantAnswer
        entry={answer([
          ev(2, 'assistant_thinking_delta', { seq: 1, text: '先看条款' }),
          ev(6, 'assistant_message', { seq: 1, text: '结论' }),
        ])}
      />,
    )
    expect(html).toContain('已思考 4 秒')
    expect(html).toMatch(/<details[^>]*data-zk="m-chat-thinking"/)
  })
})

describe('手机端思考态与停止', () => {
  it('刚发送：正在思考（不是 "正在处理…"）', async () => {
    const html = await wrap(<MobileStreamStatus chat={chat([])} />)
    expect(html).toContain('正在思考')
  })
  it('有进行中的任务时显示停止按钮，否则不显示', async () => {
    expect(await wrap(<MobileStopButton chat={chat([ev(1, 'state_change', { to: 'running' })])} />)).toContain(
      'data-action="m-assistant-stop"',
    )
    expect(await wrap(<MobileStopButton chat={chat([ev(1, 'state_change', { to: 'done' })])} />)).not.toContain(
      'm-assistant-stop',
    )
  })
  it('等你回答 / 确认时也显示停止（放弃这件事，B6）', async () => {
    for (const to of ['waiting_user', 'waiting_approval']) {
      expect(await wrap(<MobileStopButton chat={chat([ev(1, 'state_change', { to })])} />)).toContain(
        'data-action="m-assistant-stop"',
      )
    }
  })
  it('回到底部按钮：在底部时不显示，离开后显示 "有新内容"', async () => {
    expect(
      await wrap(<MobileJumpToBottom stick={{ atBottom: true, hasNew: false, toBottom: () => {} }} />),
    ).not.toContain('m-assistant-to-bottom')
    const html = await wrap(<MobileJumpToBottom stick={{ atBottom: false, hasNew: true, toBottom: () => {} }} />)
    expect(html).toContain('data-action="m-assistant-to-bottom"')
    expect(html).toContain('有新内容')
  })
})

describe('取消提示不重复', () => {
  it('回复已标注 "已停止" 时，任务的取消提示不再单独显示', () => {
    const stopped = chat([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'assistant_delta', { seq: 1, text: '正在' }),
      ev(3, 'state_change', { to: 'cancelled' }),
    ])
    expect(stoppedAnswerShown(stopped, 't1')).toBe(true)
    expect(stoppedAnswerShown(chat([ev(1, 'state_change', { to: 'cancelled' })]), 't1')).toBe(false)
  })
})
