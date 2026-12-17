import { describe, expect, it } from 'vitest'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  hydrateConversation,
  initialConversationState,
  isNearBottom,
  nextRevealLength,
  runningTaskIds,
  stoppableTaskIds,
  streamPhase,
} from './assistantThread.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'

const ev = (taskId: string, seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId,
  seq,
  at: `2026-12-16T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})
const run = (s: ConversationState, events: AgentTaskEvent[]) => events.reduce(applyAgentEvent, s)
const assistants = (s: ConversationState) => s.entries.filter((e) => e.kind === 'assistant')
const start = () =>
  run(appendUserMessage(initialConversationState(), 't1', '分析合同'), [ev('t1', 1, 'state_change', { to: 'running' })])

describe('思考过程（assistant_thinking_delta，ADR-325）', () => {
  it('思考增量累积到该回合的回复条目上，记录开始时间；正文开始时记录结束时间', () => {
    let s = run(start(), [
      ev('t1', 2, 'assistant_thinking_delta', { seq: 1, index: 0, text: '先看' }),
      ev('t1', 3, 'assistant_thinking_delta', { seq: 1, index: 1, text: '合同' }),
    ])
    expect(assistants(s)).toHaveLength(1)
    expect(assistants(s)[0]).toMatchObject({
      id: 'assistant:t1:turn:1',
      text: '',
      thinking: '先看合同',
      streaming: true,
      thinkingStartedAt: '2026-12-16T09:00:02Z',
    })
    expect(assistants(s)[0]?.thinkingEndedAt).toBeUndefined()
    s = applyAgentEvent(s, ev('t1', 5, 'assistant_delta', { seq: 1, index: 0, text: '结论' }))
    expect(assistants(s)[0]).toMatchObject({
      text: '结论',
      thinking: '先看合同',
      thinkingEndedAt: '2026-12-16T09:00:05Z',
    })
  })

  it('整段消息到达时保留思考，补齐结束时间；truncated 标记保留', () => {
    const s = run(start(), [
      ev('t1', 2, 'assistant_thinking_delta', { seq: 1, index: 0, text: '想', truncated: true }),
      ev('t1', 4, 'assistant_message', { seq: 1, text: '答案' }),
    ])
    expect(assistants(s)[0]).toMatchObject({
      text: '答案',
      thinking: '想',
      thinkingTruncated: true,
      streaming: false,
      thinkingEndedAt: '2026-12-16T09:00:04Z',
    })
  })

  it('只有思考、没有正文（直接调用工具）：整段消息到达后结束流式，保留思考条目', () => {
    const s = run(start(), [
      ev('t1', 2, 'assistant_thinking_delta', { seq: 1, index: 0, text: '需要查询' }),
      ev('t1', 3, 'assistant_message', { seq: 1, text: '', toolCalls: [{ callId: 'c1' }] }),
    ])
    expect(assistants(s)[0]).toMatchObject({ text: '', thinking: '需要查询', streaming: false })
  })
})

describe('停止生成（ADR-324）', () => {
  it('任务取消：流式中的回复结束流式并标记已停止，保留已生成文字', () => {
    const s = run(start(), [
      ev('t1', 2, 'assistant_delta', { seq: 1, index: 0, text: '正在整理' }),
      ev('t1', 3, 'state_change', { to: 'cancelled' }),
    ])
    expect(assistants(s)[0]).toMatchObject({ text: '正在整理', streaming: false, stopped: true })
  })

  it('取消之后迟到的增量与思考不再显示', () => {
    const s = run(start(), [
      ev('t1', 2, 'assistant_delta', { seq: 1, index: 0, text: '正在' }),
      ev('t1', 3, 'state_change', { to: 'cancelled' }),
      ev('t1', 4, 'assistant_delta', { seq: 1, index: 1, text: '整理' }),
      ev('t1', 5, 'assistant_thinking_delta', { seq: 2, index: 0, text: '想' }),
    ])
    expect(assistants(s)).toHaveLength(1)
    expect(assistants(s)[0]?.text).toBe('正在')
  })

  it('已结束的回复不会被标记已停止', () => {
    const s = run(start(), [
      ev('t1', 2, 'assistant_message', { seq: 1, text: '完成了' }),
      ev('t1', 3, 'state_change', { to: 'cancelled' }),
    ])
    expect(assistants(s)[0]?.stopped).toBeUndefined()
  })

  it('任务失败或本回合失败：结束流式（不再闪光标），文字保留', () => {
    const a = run(start(), [
      ev('t1', 2, 'assistant_delta', { seq: 1, index: 0, text: '一半' }),
      ev('t1', 3, 'state_change', { to: 'failed', error: { reason: 'model_error' } }),
    ])
    expect(assistants(a)[0]).toMatchObject({ text: '一半', streaming: false })
    const b = run(start(), [
      ev('t1', 2, 'assistant_delta', { seq: 1, index: 0, text: '一半' }),
      ev('t1', 3, 'turn_failed', { seq: 1, reason: 'model_error', retryable: true }),
    ])
    expect(assistants(b)[0]).toMatchObject({ text: '一半', streaming: false })
  })

  it('重建对话（事件快照重放）与实时归约一致', () => {
    const s = hydrateConversation(
      {
        conversation: { id: 'c1', title: 'x' },
        messages: [],
        tasks: [{ id: 't1', state: 'cancelled', goal: '分析合同' }],
      } as never,
      {
        t1: [
          ev('t1', 1, 'state_change', { to: 'running' }),
          ev('t1', 2, 'assistant_delta', { seq: 1, index: 0, text: '正在' }),
          ev('t1', 3, 'state_change', { to: 'cancelled' }),
          ev('t1', 4, 'assistant_delta', { seq: 1, index: 1, text: '整理' }),
        ],
      },
    )
    const a = s.entries.filter((e) => e.kind === 'assistant')
    expect(a.at(-1)).toMatchObject({ text: '正在', streaming: false, stopped: true })
  })
})

describe('平滑吐字速率（nextRevealLength，ADR-323）', () => {
  it('没有积压时不变；积压少时每帧至少 1 字', () => {
    expect(nextRevealLength(10, 10, 16)).toBe(10)
    expect(nextRevealLength(10, 11, 16)).toBe(11)
    expect(nextRevealLength(0, 5, 1)).toBe(1)
  })
  it('按基础速率约每秒 60 字', () => {
    expect(nextRevealLength(0, 1000, 100)).toBeGreaterThanOrEqual(6)
  })
  it('积压越多越快：约 0.35 秒追平，一帧最多 120 字', () => {
    expect(nextRevealLength(0, 350, 16)).toBe(16)
    expect(nextRevealLength(0, 100000, 16)).toBe(120)
  })
  it('不会切断代理对（emoji）', () => {
    const s = 'a😀b'
    expect(nextRevealLength(1, s.length, 1, s)).toBe(3)
  })
  it('目标变短（整段替换）时直接对齐', () => {
    expect(nextRevealLength(20, 10, 16)).toBe(10)
  })
})

describe('滚动位置（isNearBottom）', () => {
  it('距离底部 80px 内算在底部', () => {
    expect(isNearBottom({ scrollHeight: 1000, scrollTop: 530, clientHeight: 400 })).toBe(true)
    expect(isNearBottom({ scrollHeight: 1000, scrollTop: 500, clientHeight: 400 })).toBe(false)
  })
})

describe('思考态阶段（streamPhase，ADR-323）', () => {
  it('没有进行中的任务时不显示', () => {
    expect(streamPhase(initialConversationState())).toBeUndefined()
    const s = run(start(), [ev('t1', 2, 'state_change', { to: 'done' })])
    expect(streamPhase(s)).toBeUndefined()
  })
  it('刚发送 / 排队：正在思考', () => {
    expect(streamPhase(appendUserMessage(initialConversationState(), 't1', 'x'))).toEqual({ phase: 'thinking' })
    expect(streamPhase(start())).toEqual({ phase: 'thinking' })
  })
  it('正文正在输出（光标即指示）或思考块在显示时不重复显示', () => {
    expect(streamPhase(run(start(), [ev('t1', 2, 'assistant_delta', { seq: 1, text: '好' })]))).toBeUndefined()
    expect(streamPhase(run(start(), [ev('t1', 2, 'assistant_thinking_delta', { seq: 1, text: '想' })]))).toBeUndefined()
  })
  it('步骤执行中由步骤摘要显示进度，不重复', () => {
    const s = run(start(), [ev('t1', 2, 'tool_started', { callId: 'c1', title: '查询客户' })])
    expect(streamPhase(s)).toBeUndefined()
  })
  it('步骤结束后等待模型：由处理过程那一行显示 "正在处理…"，末尾不再重复（ADR-367）', () => {
    const s = run(start(), [
      ev('t1', 2, 'tool_started', { callId: 'c1', title: '查询客户' }),
      ev('t1', 3, 'tool_result', { callId: 'c1', ok: true }),
    ])
    expect(streamPhase(s)).toBeUndefined()
  })
  it('只有思考的回合结束、等下一步：由处理过程那一行显示', () => {
    const s = run(start(), [
      ev('t1', 2, 'assistant_thinking_delta', { seq: 1, text: '想' }),
      ev('t1', 3, 'assistant_message', { seq: 1, text: '' }),
    ])
    expect(streamPhase(s)).toBeUndefined()
  })
  it('回答已经输出完、任务还没结束：正在整理结果', () => {
    const s = run(start(), [ev('t1', 2, 'assistant_message', { seq: 1, text: '好了' })])
    expect(streamPhase(s)).toEqual({ phase: 'composing' })
  })
  it('等待员工处理时不显示', () => {
    expect(streamPhase(run(start(), [ev('t1', 2, 'state_change', { to: 'waiting_user' })]))).toBeUndefined()
  })
})

describe('可以停止的任务（stoppableTaskIds，B6）', () => {
  it('等你回答 / 等你确认 / 暂停中的任务也可以放弃；终态不算', () => {
    let s = appendUserMessage(initialConversationState(), 't1', 'a')
    s = run(s, [ev('t1', 1, 'state_change', { to: 'waiting_user' })])
    s = appendUserMessage(s, 't2', 'b')
    s = run(s, [ev('t2', 1, 'state_change', { to: 'waiting_approval' })])
    expect(stoppableTaskIds(s)).toEqual(['t1', 't2'])
    expect(runningTaskIds(s)).toEqual([])
    s = run(s, [ev('t1', 2, 'state_change', { to: 'cancelled' }), ev('t2', 2, 'state_change', { to: 'blocked' })])
    expect(stoppableTaskIds(s)).toEqual(['t2'])
  })
})

describe('进行中的任务（runningTaskIds，停止生成）', () => {
  it('排队 / 执行中的任务可停止；等待与终态不算', () => {
    let s = appendUserMessage(initialConversationState(), 't1', 'a')
    expect(runningTaskIds(s)).toEqual(['t1'])
    s = run(s, [ev('t1', 1, 'state_change', { to: 'running' })])
    s = appendUserMessage(s, 't2', 'b')
    s = run(s, [ev('t2', 1, 'state_change', { to: 'waiting_user' })])
    expect(runningTaskIds(s)).toEqual(['t1'])
    s = run(s, [ev('t1', 2, 'state_change', { to: 'done' })])
    expect(runningTaskIds(s)).toEqual([])
  })
})
