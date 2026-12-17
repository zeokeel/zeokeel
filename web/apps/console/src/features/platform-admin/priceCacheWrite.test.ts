import { describe, expect, it } from 'vitest'
import { pricePayload } from './billingLogic.ts'

// 缓存写入单价（ADR-281）：留空按输入价；填写时与其他单价同样校验。
describe('pricePayload 缓存写入单价', () => {
  const base = { modelId: 'qwen-max', inputPerMtok: '2', outputPerMtok: '6', cacheReadPerMtok: '', currency: 'CNY' }
  it('留空不发送', () => {
    const r = pricePayload({ ...base, cacheWritePerMtok: '' })
    expect(r.ok && r.input).not.toHaveProperty('cacheWritePerMtok')
  })
  it('填写时发送', () => {
    const r = pricePayload({ ...base, cacheWritePerMtok: '2.5' })
    expect(r.ok && r.input.cacheWritePerMtok).toBe(2.5)
  })
  it('格式错误时报错', () => {
    const r = pricePayload({ ...base, cacheWritePerMtok: 'x' })
    expect(r.ok ? undefined : r.errors.cacheWritePerMtok).toBe('invalid')
  })
})
