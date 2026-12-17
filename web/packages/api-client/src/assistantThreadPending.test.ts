import { describe, expect, it } from 'vitest'
import { changesPendingWork } from './assistantThread.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'

const ev = (type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId: 't1',
  seq: 3,
  at: '2026-12-16T09:00:00Z',
  type,
  payload,
})

// fix8 X2：任务进入或离开"等员工处理"（确认、回答、审批）时，"待我处理"汇总与待办计数要立即失效，
// 侧栏角标随之增加或减少（N7 只做了停止后减少）。
describe('changesPendingWork（fix8 X2）', () => {
  it('进入等待：等你确认 / 回答、等审批、等外部', () => {
    expect(changesPendingWork(ev('state_change', { from: 'running', to: 'waiting_user' }))).toBe(true)
    expect(changesPendingWork(ev('state_change', { to: 'waiting_approval' }))).toBe(true)
    expect(changesPendingWork(ev('state_change', { to: 'waiting_external' }))).toBe(true)
  })
  it('离开等待（已处理、被停止、过期）也算', () => {
    expect(changesPendingWork(ev('state_change', { from: 'waiting_user', to: 'running' }))).toBe(true)
    expect(changesPendingWork(ev('state_change', { from: 'waiting_user', to: 'cancelled' }))).toBe(true)
  })
  it('与等待无关的状态变化、其他事件不算', () => {
    expect(changesPendingWork(ev('state_change', { from: 'queued', to: 'running' }))).toBe(false)
    expect(changesPendingWork(ev('state_change', { from: 'running', to: 'done' }))).toBe(false)
    expect(changesPendingWork(ev('text_delta', { to: 'waiting_user' }))).toBe(false)
  })
})
