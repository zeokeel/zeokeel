import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { searchErrorKey, searchRetry } from './SearchPage.tsx'

const notFound = new ApiError(404, { code: 'not_found', message: '能力 crm.search 不存在', retryable: false })

describe('检索（<app>.search 只在对象声明 search.fields 时生成，第 10.4 节）', () => {
  it('能力不存在时不重试（否则页面一直转圈），并提示本应用未启用检索', () => {
    expect(searchRetry(0, notFound)).toBe(false)
    expect(searchErrorKey(notFound)).toBe('search.notEnabled')
  })
  it('其他错误按原消息显示，可重试一次', () => {
    const e = new Error('网络错误')
    expect(searchRetry(0, e)).toBe(true)
    expect(searchRetry(1, e)).toBe(false)
    expect(searchErrorKey(e)).toBeUndefined()
  })
})
