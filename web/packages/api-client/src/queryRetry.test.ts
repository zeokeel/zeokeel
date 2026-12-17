import { describe, expect, it } from 'vitest'
import { ApiError, errorFromResponse, isTransientError, shouldRetryQuery } from './index.ts'

const net = new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true })

describe('shouldRetryQuery：查询只对网络错误与 5xx 有限重试（ADR-130）', () => {
  it.each([400, 401, 403, 404, 409, 422, 428, 429])('HTTP %i 不重试', (status) => {
    expect(shouldRetryQuery(0, errorFromResponse(status, {}))).toBe(false)
  })

  it('网络错误与 5xx 最多重试 2 次', () => {
    for (const e of [net, errorFromResponse(500, {}), errorFromResponse(503, {})]) {
      expect(shouldRetryQuery(0, e)).toBe(true)
      expect(shouldRetryQuery(1, e)).toBe(true)
      expect(shouldRetryQuery(2, e)).toBe(false)
    }
  })

  it('非 ApiError 的前端异常不重试（重试不会改变结果）', () => {
    expect(shouldRetryQuery(0, new TypeError('x is not a function'))).toBe(false)
  })
})

describe('isTransientError：加载失败时是否提供 "重试"', () => {
  it('网络错误、5xx（含平台缺陷）可以再试一次', () => {
    expect(isTransientError(net)).toBe(true)
    expect(isTransientError(errorFromResponse(500, { code: 'internal', message: 'x' }))).toBe(true)
    expect(isTransientError(errorFromResponse(503, {}))).toBe(true)
  })

  it('4xx 不提供重试（结果不会变）', () => {
    expect(isTransientError(errorFromResponse(403, {}))).toBe(false)
    expect(isTransientError(errorFromResponse(404, {}))).toBe(false)
    expect(isTransientError(errorFromResponse(422, {}))).toBe(false)
  })

  it('429 限流可以稍后再试', () => {
    expect(isTransientError(errorFromResponse(429, {}))).toBe(true)
  })

  it('非 ApiError 保持可重试', () => {
    expect(isTransientError(new Error('x'))).toBe(true)
  })
})
