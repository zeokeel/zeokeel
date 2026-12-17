import { QueryClient } from '@tanstack/react-query'
import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it, vi } from 'vitest'
import { stopTasks } from './MobileStream.tsx'

// N7（ADR-374）：手机端停止后，待我处理、待办、任务与会话列表立即刷新
describe('手机端 stopTasks', () => {
  it('取消成功（含恰好已结束）：让待我处理、待办、任务列表、会话列表失效', async () => {
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    const call = vi
      .fn()
      .mockResolvedValueOnce({})
      .mockRejectedValueOnce(new ApiError(409, { code: 'conflict', message: '已结束', retryable: false }))
    await stopTasks({ call } as never, qc, ['t1', 't2'])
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
  it('取消失败：抛出，不刷新', async () => {
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    const call = vi.fn().mockRejectedValue(new ApiError(500, { code: 'internal', message: 'x', retryable: false }))
    await expect(stopTasks({ call } as never, qc, ['t1'])).rejects.toBeInstanceOf(ApiError)
    expect(spy).not.toHaveBeenCalled()
  })
})
