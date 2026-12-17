import { describe, expect, it } from 'vitest'
import { canAbort, canResume, pollInterval } from './poll.ts'

describe('迁移进度轮询（第 12.5 节）', () => {
  it('进行中每 2 秒轮询，结束或失败后停止', () => {
    expect(pollInterval('approved')).toBe(2000)
    expect(pollInterval('running')).toBe(2000)
    expect(pollInterval('completed')).toBe(false)
    expect(pollInterval('aborted')).toBe(false)
    expect(pollInterval('failed')).toBe(false)
    expect(pollInterval('paused')).toBe(false)
    expect(pollInterval(undefined)).toBe(2000)
  })
  it('失败或暂停时可续跑；未结束时可中止', () => {
    expect(canResume('failed')).toBe(true)
    expect(canResume('paused')).toBe(true)
    expect(canResume('running')).toBe(false)
    expect(canAbort('running')).toBe(true)
    expect(canAbort('failed')).toBe(true)
    expect(canAbort('completed')).toBe(false)
    expect(canAbort('aborted')).toBe(false)
  })
})
