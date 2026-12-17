import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AgentTaskEvent, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { Composer } from './Composer.tsx'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  initialConversationState,
} from './personalAssistant.ts'
import { ThinkingRow, ThreadEntries } from './ThreadView.tsx'
import { useStopGeneration } from './useStopGeneration.ts'

// 流式呈现（第 21.3.4.2 节，ADR-323～325）：光标、思考过程、已停止、思考态、停止按钮与输入框
const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const ev = (seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId: 't1',
  seq,
  at: `2026-12-16T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})
const wrap = (node: ReactNode) =>
  renderHtml(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>
        <App>{node}</App>
      </RendererProvider>
    </QueryClientProvider>,
  )
const chat = (events: AgentTaskEvent[]): ConversationState =>
  events.reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '分析合同'))
const entries = (s: ConversationState) => wrap(<ThreadEntries chat={s} onAnswered={() => {}} onRetry={() => {}} />)

describe('回复正文：光标与已停止', () => {
  it('输出中：末尾是闪烁光标', async () => {
    const html = await entries(
      chat([ev(1, 'state_change', { to: 'running' }), ev(2, 'assistant_delta', { seq: 1, text: '正在整理' })]),
    )
    expect(html).toMatch(/<span data-zk="chat-assistant-caret"[^>]*class="zk-stream-caret"/)
    expect(html).toContain('正在整理')
  })
  it('停止后：没有光标，末尾标注 "已停止"', async () => {
    const html = await entries(
      chat([
        ev(1, 'state_change', { to: 'running' }),
        ev(2, 'assistant_delta', { seq: 1, text: '正在整理' }),
        ev(3, 'state_change', { to: 'cancelled' }),
      ]),
    )
    expect(html).not.toContain('chat-assistant-caret')
    expect(html).toMatch(/data-zk="chat-stopped"[^>]*>已停止/)
  })
  it('回复已标注 "已停止" 时不再重复一行取消提示；没有回复文字时保留取消提示', async () => {
    const withText = await entries(
      chat([
        ev(1, 'state_change', { to: 'running' }),
        ev(2, 'assistant_delta', { seq: 1, text: '正在整理' }),
        ev(3, 'state_change', { to: 'cancelled' }),
      ]),
    )
    expect(withText).not.toContain('data-code="cancelled"')
    const noText = await entries(
      chat([ev(1, 'state_change', { to: 'running' }), ev(2, 'state_change', { to: 'cancelled' })]),
    )
    expect(noText).toContain('data-code="cancelled"')
  })
})

describe('思考过程（ADR-325）', () => {
  it('思考中、还没有正文：显示 "思考中…" 与最近的思考内容，不出现空的回复气泡', async () => {
    const html = await entries(
      chat([
        ev(1, 'state_change', { to: 'running' }),
        ev(2, 'assistant_thinking_delta', { seq: 1, text: '先看合同条款' }),
      ]),
    )
    // 思考归入处理过程一行（ADR-367）："正在思考…"，原文默认收起
    expect(html).toMatch(/data-zk="chat-process"[^>]*data-status="thinking"/)
    expect(html).toContain('正在思考…')
    expect(html).not.toContain('先看合同条款')
    expect(html).not.toContain('data-zk="chat-assistant"')
  })
  it('思考结束：折叠为 "已思考 N 秒"，默认不展开内容', async () => {
    const html = await entries(
      chat([
        ev(1, 'state_change', { to: 'running' }),
        ev(2, 'assistant_thinking_delta', { seq: 1, text: '先看合同条款' }),
        ev(7, 'assistant_message', { seq: 1, text: '结论如下' }),
      ]),
    )
    expect(html).toMatch(/data-zk="chat-process"[^>]*data-status="done"/)
    expect(html).toContain('已思考 5 秒')
    expect(html).not.toContain('先看合同条款')
    expect(html).toContain('结论如下')
  })
  it('不足 1 秒时显示 "已思考"，不显示 0 秒', async () => {
    const html = await entries(
      chat([
        ev(2, 'assistant_thinking_delta', { seq: 1, text: '想' }),
        ev(2, 'assistant_message', { seq: 1, text: '好' }),
      ]),
    )
    expect(html).toContain('已思考')
    expect(html).not.toContain('0 秒')
  })
})

describe('思考态（ThinkingRow，修 B2）', () => {
  it('刚发送：脉动点 + "正在思考"，不再是骨架方块和 "正在输入"', async () => {
    const html = await wrap(<ThinkingRow chat={chat([])} />)
    expect(html).toContain('zk-ai-pulse')
    expect(html).toContain('正在思考')
    expect(html).not.toContain('正在输入')
    expect(html).not.toContain('ant-skeleton')
  })
  it('步骤结束、等待模型：由处理过程那一行显示，末尾不重复（ADR-367）', async () => {
    const html = await wrap(
      <ThinkingRow
        chat={chat([
          ev(1, 'state_change', { to: 'running' }),
          ev(2, 'tool_started', { callId: 'c1', title: '查询客户' }),
          ev(3, 'tool_result', { callId: 'c1', ok: true }),
        ])}
      />,
    )
    expect(html).not.toContain('data-zk="assistant-thinking"')
  })
  it('回答已输出完、任务还在收尾：正在整理结果', async () => {
    const html = await wrap(
      <ThinkingRow
        chat={chat([ev(1, 'state_change', { to: 'running' }), ev(2, 'assistant_message', { seq: 1, text: '好了' })])}
      />,
    )
    expect(html).toContain('正在整理结果')
  })
  it('正文输出中不显示（光标即指示）', async () => {
    const html = await wrap(
      <ThinkingRow
        chat={chat([ev(1, 'state_change', { to: 'running' }), ev(2, 'assistant_delta', { seq: 1, text: '好' })])}
      />,
    )
    expect(html).not.toContain('data-zk="assistant-thinking"')
  })
})

function Probe({ s }: { s: ConversationState }) {
  const stop = useStopGeneration(s)
  return <span data-running={stop.running} data-waiting={stop.waiting} />
}

describe('输入框：停止按钮与占位符（ADR-324，修 P15）', () => {
  const base = { composer: { status: 'idle' } as const, onSend: async () => true, onEdit: () => {} }
  it('有进行中的任务且没有输入：发送键换成 "停止"', async () => {
    const html = await wrap(<Composer {...base} stop={{ running: true, stopping: false, stop: () => {} }} />)
    expect(html).toMatch(/data-action="assistant-stop"/)
    expect(html).toContain('停止')
    expect(html).not.toContain('data-action="assistant-send"')
  })
  it('任务在等你回答 / 确认时也能停止（放弃这件事，B6）', async () => {
    const waiting = chat([ev(1, 'state_change', { to: 'waiting_user' })])
    expect(await wrap(<Probe s={waiting} />)).toContain('data-running="true" data-waiting="true"')
    const confirm = chat([ev(1, 'state_change', { to: 'waiting_approval' })])
    expect(await wrap(<Probe s={confirm} />)).toContain('data-running="true" data-waiting="true"')
    const html = await wrap(
      <Composer {...base} stop={{ running: true, waiting: true, stopping: false, stop: () => {} }} />,
    )
    expect(html).toMatch(/data-action="assistant-stop"[^>]*title="放弃这件事（助理不再等你处理）"/)
  })
  it('没有进行中的任务：只有发送键', async () => {
    const html = await wrap(<Composer {...base} stop={{ running: false, stopping: false, stop: () => {} }} />)
    expect(html).not.toContain('assistant-stop')
    expect(html).toContain('data-action="assistant-send"')
  })
  it('占位符不再塞操作提示；空输入时发送键为 "空" 样式', async () => {
    const html = await wrap(<Composer {...base} />)
    expect(html).toMatch(/placeholder="交代一件事…?"/)
    expect(html).not.toMatch(/placeholder="[^"]*Enter/)
    expect(html).toMatch(
      /data-action="assistant-send"[^>]*data-empty="true"|data-empty="true"[^>]*data-action="assistant-send"/,
    )
  })
})
