import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { searchDisabled, searchPath } from './search.ts'

describe('移动端应用内检索（ADR-117，第 13.2.3 节）', () => {
  it('检索页地址带关键词（正式版与测试版）', () => {
    expect(searchPath('crm', ' 甲 公司 ')).toBe('/a/crm/search?q=%E7%94%B2%20%E5%85%AC%E5%8F%B8')
    expect(searchPath('crm', '', 'test')).toBe('/t/crm/search')
  })
  it('应用没有可检索的对象（能力不存在）时显示固定提示', () => {
    expect(searchDisabled(new ApiError(404, { code: 'not_found', message: 'x', retryable: false }))).toBe(true)
    expect(searchDisabled(new Error('x'))).toBe(false)
  })
})
