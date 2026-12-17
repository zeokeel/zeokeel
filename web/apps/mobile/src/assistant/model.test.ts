import { assistantThread } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { entryAction, sendReducer } from './model.ts'

const { appendUserMessage, applyAgentEvent, initialConversationState } = assistantThread
const ev = (seq: number, type: string, payload: Record<string, unknown> = {}) => ({
  taskId: 't1',
  seq,
  at: '2026-12-14T09:00:00Z',
  type,
  payload,
})

describe('移动端助理：条目上的处理入口（不留死路）', () => {
  it('等待确认 → 去确认页（带确认 ID）；审批 → 待办；处理后不再给入口', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '新建客户')
    s = applyAgentEvent(
      s,
      ev(1, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'cf-1' } }),
    )
    const n = s.entries.find((e) => e.kind === 'notice')
    expect(n && entryAction(n, s)).toEqual({ kind: 'confirm', id: 'cf-1' })
    s = applyAgentEvent(s, ev(2, 'state_change', { to: 'running' }))
    const n2 = s.entries.find((e) => e.kind === 'notice')
    expect(n2 && entryAction(n2, s)).toBeUndefined()

    let a = appendUserMessage(initialConversationState(), 't1', '报销')
    a = applyAgentEvent(
      a,
      ev(1, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'approval', id: 'ap' } }),
    )
    const na = a.entries.find((e) => e.kind === 'notice')
    expect(na && entryAction(na, a)).toEqual({ kind: 'todo' })
  })

  it('阻塞 → 继续 / 停止；失败 → 重试（带原话）', () => {
    let b = appendUserMessage(initialConversationState(), 't1', '整理合同')
    b = applyAgentEvent(b, ev(1, 'state_change', { to: 'blocked', error: { reason: 'timeout' } }))
    const nb = b.entries.find((e) => e.kind === 'notice')
    expect(nb && entryAction(nb, b)).toEqual({ kind: 'blocked', taskId: 't1' })
    let f = appendUserMessage(initialConversationState(), 't1', '整理合同')
    f = applyAgentEvent(f, ev(1, 'state_change', { to: 'failed', error: { reason: 'timeout' } }))
    const nf = f.entries.find((e) => e.kind === 'notice')
    expect(nf && entryAction(nf, f)).toEqual({ kind: 'retry', goal: '整理合同' })
  })
})

describe('发送状态机', () => {
  it('idle → sending → idle / failed；编辑后清除失败', () => {
    let s = sendReducer({ status: 'idle' }, { type: 'send' })
    expect(s).toEqual({ status: 'sending' })
    expect(sendReducer(s, { type: 'send' })).toBe(s) // 发送中重复点击无效
    s = sendReducer(s, { type: 'failed', error: 'x' })
    expect(s).toEqual({ status: 'failed', error: 'x' })
    expect(sendReducer(s, { type: 'edit' })).toEqual({ status: 'idle' })
    expect(sendReducer({ status: 'sending' }, { type: 'done' })).toEqual({ status: 'idle' })
  })
})
