import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { isUnauthenticated } from './session.ts'

describe('isUnauthenticated', () => {
  it('401 / unauthenticated 需要登录', () => {
    expect(isUnauthenticated(new ApiError(401, { code: 'unauthenticated', message: '', retryable: false }))).toBe(true)
    expect(isUnauthenticated(new ApiError(403, { code: 'forbidden', message: '', retryable: false }))).toBe(false)
    expect(isUnauthenticated(new Error('x'))).toBe(false)
  })
})
