import { QueryClient } from '@tanstack/react-query'
import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it, vi } from 'vitest'
import { stopTasks } from './useStopGeneration.ts'

// N7（ADR-374）：停止成功后，侧栏 "待我处理" 角标、待办计数、任务列表与会话列表立即刷新
describe('stopTasks：停止后让待办与任务查询失效', () => {
  it('全部取消成功：使待我处理、待办计数、任务列表、会话列表失效', async () => {
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    const call = vi.fn(async () => ({}))
    await stopTasks({ call } as never, qc, ['t1', 't2'])
    expect(call).toHaveBeenCalledTimes(2)
    expect(call.mock.calls.map((c) => (c as unknown[])[0])).toEqual([
      'platform.agent.task.cancel',
      'platform.agent.task.cancel',
    ])
    const keys = spy.mock.calls.map((c) => JSON.stringify(c[0]?.queryKey))
    expect(keys).toEqual(
      expect.arrayContaining([
        JSON.stringify(['me-pending']),
        JSON.stringify(['todo']),
        JSON.stringify(['platform.agent.task.list']),
        JSON.stringify(['platform.assistant.conversation.list']),
      ]),
    )
  })

  it('任务恰好已结束（conflict）也算成功，同样刷新', async () => {
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    const call = vi.fn(async () => {
      throw new ApiError(409, { code: 'conflict', message: '已结束', retryable: false })
    })
    await stopTasks({ call } as never, qc, ['t1'])
    expect(spy).toHaveBeenCalled()
  })

  it('取消失败：抛出错误，不刷新', async () => {
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    const call = vi.fn(async () => {
      throw new ApiError(500, { code: 'internal', message: 'x', retryable: false })
    })
    await expect(stopTasks({ call } as never, qc, ['t1'])).rejects.toBeInstanceOf(ApiError)
    expect(spy).not.toHaveBeenCalled()
  })
})
