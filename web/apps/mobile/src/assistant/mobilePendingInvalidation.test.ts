import { QueryClient } from '@tanstack/react-query'
import { describe, expect, it, vi } from 'vitest'
import { invalidatePendingOnEvent, invalidatePendingOnResult } from './mobilePendingInvalidation.ts'

// fix8 X2：出现新的确认 / 提问（任务进入 waiting_user）时，"待我处理"数字立即增加——
// 让待我处理汇总、待办计数与任务列表失效（N7 做了停止后减少的方向）。
const keysOf = (spy: { mock: { calls: unknown[][] } }) =>
  spy.mock.calls.map((c) => JSON.stringify((c[0] as { queryKey?: unknown } | undefined)?.queryKey))

describe('待办计数随任务等待状态失效（fix8 X2）', () => {
  it('收到进入 waiting_user 的事件：待我处理、待办、任务列表失效', () => {
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    invalidatePendingOnEvent(qc, {
      taskId: 't1',
      seq: 9,
      at: '2026-12-16T09:00:00Z',
      type: 'state_change',
      payload: { from: 'running', to: 'waiting_user' },
    })
    expect(keysOf(spy)).toEqual(
      expect.arrayContaining([
        JSON.stringify(['me-pending']),
        JSON.stringify(['todo']),
        JSON.stringify(['platform.agent.task.list']),
      ]),
    )
  })
  it('事件流以等待状态收尾（onResult）也失效', () => {
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    invalidatePendingOnResult(qc, { taskId: 't1', state: 'waiting_user', lastSeq: 9 })
    expect(keysOf(spy)).toContain(JSON.stringify(['me-pending']))
  })
  it('与等待无关的事件不失效', () => {
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    invalidatePendingOnEvent(qc, { taskId: 't1', seq: 2, at: '', type: 'text_delta', payload: {} })
    invalidatePendingOnEvent(qc, { taskId: 't1', seq: 3, at: '', type: 'state_change', payload: { to: 'running' } })
    invalidatePendingOnResult(qc, { taskId: 't1', state: 'done', lastSeq: 9 })
    expect(spy).not.toHaveBeenCalled()
  })
})
