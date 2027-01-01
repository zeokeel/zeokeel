import { describe, expect, it, vi } from 'vitest'
import {
  answerCopyText,
  feedbackMap,
  listAssistantFeedback,
  messageActionTargets,
  setAssistantFeedback,
  taskTiming,
  titlePollInterval,
  truncateFromTask,
} from './assistantMessageActions.ts'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  hydrateConversation,
  initialConversationState,
} from './assistantThread.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'
import { personalChat } from './personalAssistant.ts'

const ev = (
  taskId: string,
  seq: number,
  type: string,
  payload: Record<string, unknown> = {},
  at?: string,
): AgentTaskEvent => ({
  taskId,
  seq,
  at: at ?? `2026-12-16T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})
const run = (s: ConversationState, events: AgentTaskEvent[]) => events.reduce(applyAgentEvent, s)

function twoTurns(): ConversationState {
  let s = appendUserMessage(initialConversationState(), 't1', '第一问')
  s = run(s, [
    ev('t1', 1, 'state_change', { to: 'running' }, '2026-12-16T09:00:01Z'),
    ev('t1', 2, 'assistant_message', { seq: 1, text: '第一段' }),
    ev('t1', 3, 'assistant_message', { seq: 2, text: '**第二段**' }),
    ev('t1', 4, 'state_change', { to: 'done' }, '2026-12-16T09:00:22Z'),
  ])
  s = appendUserMessage(s, 't2', '第二问')
  s = run(s, [
    ev('t2', 1, 'state_change', { to: 'running' }),
    ev('t2', 2, 'assistant_message', { seq: 1, text: '答二' }),
  ])
  return s
}

describe('停止后的操作栏与继续（U5，ADR-367）', () => {
  it('停止时还没有回答文字：操作栏挂在 "已停止" 提示下，最后一轮可以继续和重新生成', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '写一篇长文')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'running' }),
      ev('t1', 2, 'assistant_thinking_delta', { seq: 1, text: 'plan' }),
      ev('t1', 3, 'state_change', { to: 'cancelled' }),
    ])
    const notice = s.entries.find((e) => e.kind === 'notice' && e.noticeCode === 'cancelled')
    expect(messageActionTargets(s).answers.get(notice?.id ?? '')).toEqual({
      taskId: 't1',
      canRegenerate: true,
      canContinue: true,
    })
  })
  it('停止时已有部分回答：操作栏挂在回答下，可以继续；之后又发了新消息的旧轮次不能继续', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '写一篇长文')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'running' }),
      ev('t1', 2, 'assistant_delta', { seq: 1, delta: '第一章' }),
      ev('t1', 3, 'state_change', { to: 'cancelled' }),
    ])
    const answer = s.entries.find((e) => e.kind === 'assistant')
    expect(messageActionTargets(s).answers.get(answer?.id ?? '')).toMatchObject({ canContinue: true })
    s = appendUserMessage(s, 't2', '算了')
    s = run(s, [ev('t2', 1, 'state_change', { to: 'done' })])
    expect(messageActionTargets(s).answers.get(answer?.id ?? '')).toEqual({ taskId: 't1', canRegenerate: false })
  })
  it('正常完成的回答没有 "继续"', () => {
    const s = twoTurns()
    for (const a of messageActionTargets(s).answers.values()) expect(a.canContinue).toBeUndefined()
  })
})

describe('回答操作栏的目标（ADR-331）', () => {
  it('只给已结束任务的最后一段回复；最后一轮可重新生成；进行中的不给', () => {
    const s = twoTurns()
    const targets = messageActionTargets(s)
    const last = s.entries.filter((e) => e.taskId === 't1' && e.kind === 'assistant').at(-1)
    expect(targets.answers.get(last?.id ?? '')).toEqual({ taskId: 't1', canRegenerate: false })
    expect([...targets.answers.values()].some((a) => a.taskId === 't2')).toBe(false)
    // t2 进行中：任何轮次都不能编辑重发
    expect(targets.editable.size).toBe(0)
    const done = run(s, [ev('t2', 3, 'state_change', { to: 'done' })])
    const t = messageActionTargets(done)
    expect([...t.answers.values()].find((a) => a.taskId === 't2')?.canRegenerate).toBe(true)
    expect([...t.editable]).toEqual(['user:t1', 'user:t2'])
  })
  it('复制内容为该任务全部回复的 Markdown 原文', () => {
    expect(answerCopyText(twoTurns(), 't1')).toBe('第一段\n\n**第二段**')
  })
  it('失败且没有回复文字的任务不给操作栏', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '问')
    s = run(s, [ev('t1', 1, 'state_change', { to: 'failed', error: { reason: 'model_error' } })])
    expect(messageActionTargets(s).answers.size).toBe(0)
    expect(messageActionTargets(s).editable.has('user:t1')).toBe(true)
  })
  it('只有工具调用没有回复文字的空结果也挂操作栏，可重新生成和评价', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '查一下')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'running' }),
      ev('t1', 2, 'tool_started', { callId: 'c1', capabilityId: 'crm.customer.list', title: '查询客户' }),
      ev('t1', 3, 'tool_result', { callId: 'c1', capabilityId: 'crm.customer.list', ok: true }),
      ev('t1', 4, 'state_change', { to: 'done' }),
    ])
    const result = s.entries.find((e) => e.kind === 'result')
    expect(result?.text).toBe('')
    expect(messageActionTargets(s).answers.get(result?.id ?? '')).toEqual({ taskId: 't1', canRegenerate: true })
  })
})

describe('任务用时', () => {
  it('从事件时间推出开始与完成', () => {
    expect(taskTiming(twoTurns(), 't1')).toEqual({
      startedAt: '2026-12-16T09:00:01Z',
      endedAt: '2026-12-16T09:00:22Z',
      ms: 21000,
    })
  })
  it('重建对话时用任务的创建与更新时间', () => {
    const s = hydrateConversation({
      messages: [
        { seq: 1, role: 'user', text: '问', taskId: 't1', createdAt: '2026-12-16T08:00:00Z' },
        { seq: 2, role: 'assistant', text: '答', taskId: 't1', createdAt: '2026-12-16T08:00:30Z' },
      ],
      tasks: [
        {
          id: 't1',
          goal: '问',
          state: 'done',
          origin: 'user_directive',
          createdAt: '2026-12-16T08:00:00Z',
          updatedAt: '2026-12-16T08:00:30Z',
        },
      ],
    })
    expect(taskTiming(s, 't1')).toEqual({
      startedAt: '2026-12-16T08:00:00Z',
      endedAt: '2026-12-16T08:00:30Z',
      ms: 30000,
    })
  })
})

describe('编辑重发：本地截断（ADR-332）', () => {
  it('去掉该轮及之后的条目与任务状态', () => {
    const s = run(twoTurns(), [ev('t2', 3, 'state_change', { to: 'done' })])
    const cut = truncateFromTask(s, 't2')
    expect(cut.entries.every((e) => e.taskId === 't1')).toBe(true)
    expect(Object.keys(cut.tasks ?? {})).toEqual(['t1'])
    expect(truncateFromTask(s, 't1').entries).toEqual([])
  })
})

describe('反馈接口', () => {
  it('set / list 参数与结果', async () => {
    const call = vi
      .fn()
      .mockResolvedValueOnce({ taskId: 't1', rating: 'down' })
      .mockResolvedValueOnce({
        items: [{ taskId: 't1', rating: 'down', reason: 'inaccurate', updatedAt: 'x' }],
      })
    await setAssistantFeedback({ call }, { taskId: 't1', rating: 'down', reason: 'inaccurate', comment: '  ' })
    expect(call.mock.calls[0]?.[0]).toBe('platform.assistant.feedback.set')
    expect(call.mock.calls[0]?.[1]).toEqual({ taskId: 't1', rating: 'down', reason: 'inaccurate' })
    const list = await listAssistantFeedback({ call }, 'c1')
    expect(feedbackMap(list.items).get('t1')).toEqual({ rating: 'down', reason: 'inaccurate' })
  })
  it('personal.chat 带 replaceFrom', async () => {
    const call = vi.fn().mockResolvedValue({ conversationId: 'c', taskId: 't', stream: true })
    await personalChat({ call }, { conversationId: 'c', message: 'x', replaceFrom: 't1' })
    expect(call.mock.calls[0]?.[1]).toEqual({ conversationId: 'c', message: 'x', replaceFrom: 't1' })
  })
})

describe('自动标题：列表短轮询（ADR-333）', () => {
  const now = Date.parse('2026-12-16T09:00:30Z')
  const item = (p: Record<string, unknown>) => ({
    id: 'c',
    title: '原话',
    createdAt: '2026-12-16T09:00:00Z',
    updatedAt: '2026-12-16T09:00:20Z',
    titleSource: 'message',
    lastTask: { id: 't', state: 'done' },
    ...p,
  })
  it('最新会话等待生成标题且任务刚完成：3 秒后再取', () => {
    expect(titlePollInterval([item({})], now)).toBe(3000)
  })
  it('已生成、员工改过名、任务未完成或超过 30 秒：不轮询', () => {
    expect(titlePollInterval([item({ titleSource: 'auto' })], now)).toBe(false)
    expect(titlePollInterval([item({ titleSource: 'user' })], now)).toBe(false)
    expect(titlePollInterval([item({ lastTask: { id: 't', state: 'running' } })], now)).toBe(false)
    expect(titlePollInterval([item({ updatedAt: '2026-12-16T08:59:00Z' })], now)).toBe(false)
    expect(titlePollInterval([item({ titleSource: undefined })], now)).toBe(false)
    expect(titlePollInterval([], now)).toBe(false)
  })
  // fix8 X3：被停止的对话也会生成标题（N5），停止后同样短轮询；会话的 updatedAt 停在员工发消息时（长任务停止时早已超过 30 秒），
  // 所以按任务的更新时间（lastTask.updatedAt）判断是否刚停止。
  it('任务刚被停止（按任务更新时间）：3 秒后再取', () => {
    const stopped = item({
      updatedAt: '2026-12-16T08:58:00Z',
      lastTask: { id: 't', state: 'cancelled', updatedAt: '2026-12-16T09:00:25Z' },
    })
    expect(titlePollInterval([stopped], now)).toBe(3000)
  })
  it('停止已超过 30 秒、或停止后已有标题：不轮询', () => {
    const old = item({
      updatedAt: '2026-12-16T08:58:00Z',
      lastTask: { id: 't', state: 'cancelled', updatedAt: '2026-12-16T08:59:00Z' },
    })
    expect(titlePollInterval([old], now)).toBe(false)
    const titled = item({
      titleSource: 'auto',
      lastTask: { id: 't', state: 'cancelled', updatedAt: '2026-12-16T09:00:25Z' },
    })
    expect(titlePollInterval([titled], now)).toBe(false)
  })
})
