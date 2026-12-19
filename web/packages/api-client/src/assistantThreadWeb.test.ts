import { describe, expect, it } from 'vitest'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  initialConversationState,
} from './assistantThread.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'

const ev = (taskId: string, seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId,
  seq,
  at: `2026-12-15T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})
const run = (s: ConversationState, events: AgentTaskEvent[]) => events.reduce(applyAgentEvent, s)

describe('联网工具（ADR-271～273）', () => {
  it('web_search / web_fetch 的结果带来源；只接受 http(s) 链接', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '查差旅标准')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 's1', capabilityId: 'web_search', title: '搜索：差旅标准' }),
      ev('t1', 2, 'tool_result', {
        callId: 's1',
        capabilityId: 'web_search',
        ok: true,
        web: {
          kind: 'search',
          query: '差旅标准',
          count: 3,
          sources: [
            { title: '标准', url: 'https://a.example/1', publishedAt: '2026-12-01' },
            { title: '坏链接', url: 'javascript:alert(1)' },
            { url: 'http://intra/2' },
          ],
        },
      }),
      ev('t1', 3, 'tool_started', { callId: 'f1', capabilityId: 'web_fetch', title: '读取网页：intra' }),
      ev('t1', 4, 'tool_result', {
        callId: 'f1',
        capabilityId: 'web_fetch',
        ok: true,
        web: { kind: 'fetch', url: 'http://intra/policy', site: 'intra', title: '差旅制度', status: 200 },
      }),
      ev('t1', 5, 'tool_started', { callId: 'x', capabilityId: 'web_fetch', title: '读取网页' }),
      ev('t1', 6, 'tool_result', { callId: 'x', capabilityId: 'web_fetch', ok: false, web: { kind: 'other' } }),
    ])
    const tools = s.entries.filter((e) => e.kind === 'tool')
    expect(tools[0]?.web).toEqual({
      kind: 'search',
      query: '差旅标准',
      count: 3,
      sources: [
        { title: '标准', url: 'https://a.example/1', publishedAt: '2026-12-01' },
        { title: 'http://intra/2', url: 'http://intra/2' },
      ],
    })
    expect(tools[1]?.web).toEqual({
      kind: 'fetch',
      url: 'http://intra/policy',
      site: 'intra',
      title: '差旅制度',
      status: 200,
    })
    expect(tools[2]?.web).toBeUndefined()
  })
})

describe('回复引用来源（ADR-481）', () => {
  it('assistant_message.citations 挂到回复上：只取 http(s)、按网址去重；增量回复收尾时补上', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '上海天气')
    s = run(s, [
      ev('t1', 1, 'assistant_delta', { seq: 1, delta: '晴' }),
      ev('t1', 2, 'assistant_message', {
        seq: 1,
        text: '晴',
        citations: [
          { url: 'https://w.example/sh', title: '上海天气' },
          { url: 'https://w.example/sh', title: '重复' },
          { url: 'javascript:alert(1)', title: '坏' },
          { url: 'https://b.example/t' },
        ],
      }),
    ])
    const a = s.entries.find((e) => e.kind === 'assistant')
    expect(a?.text).toBe('晴')
    expect(a?.citations).toEqual([
      { url: 'https://w.example/sh', title: '上海天气' },
      { url: 'https://b.example/t', title: 'https://b.example/t' },
    ])
  })

  it('没有引用时不带 citations', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '你好')
    s = run(s, [ev('t1', 1, 'assistant_message', { seq: 1, text: '你好' })])
    expect(s.entries.find((e) => e.kind === 'assistant')).not.toHaveProperty('citations')
  })
})
