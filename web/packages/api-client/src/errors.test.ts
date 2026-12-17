import { describe, expect, it } from 'vitest'
import { ApiError, errorFromResponse, isApiErrorCode } from './errors.ts'

describe('isApiErrorCode', () => {
  it('仅当 e 是指定错误码之一的 ApiError 时为 true', () => {
    const forbidden = new ApiError(403, { code: 'forbidden', message: '无权限', retryable: false })
    expect(isApiErrorCode(forbidden, 'forbidden')).toBe(true)
    expect(isApiErrorCode(forbidden, 'not_found', 'forbidden')).toBe(true)
    expect(isApiErrorCode(forbidden, 'not_found')).toBe(false)
    expect(isApiErrorCode(forbidden)).toBe(false)
    expect(isApiErrorCode(new Error('forbidden'), 'forbidden')).toBe(false)
    expect(isApiErrorCode({ code: 'forbidden' }, 'forbidden')).toBe(false)
    expect(isApiErrorCode(null, 'forbidden')).toBe(false)
    expect(isApiErrorCode('forbidden', 'forbidden')).toBe(false)
  })

  it('与 errorFromResponse 生成的错误码一致（含 428 确认）', () => {
    const e = errorFromResponse(409, { code: 'conflict', message: '已存在' })
    expect(isApiErrorCode(e, 'conflict')).toBe(true)
    expect(isApiErrorCode(e, 'not_found')).toBe(false)
  })
})
