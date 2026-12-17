import { describe, expect, it } from 'vitest'
import { normalizeTotpCode } from './totp.ts'

describe('normalizeTotpCode', () => {
  it('接受 6 位数字，去掉空格', () => {
    expect(normalizeTotpCode('123 456')).toBe('123456')
    expect(normalizeTotpCode('12345')).toBeUndefined()
    expect(normalizeTotpCode('12345a')).toBeUndefined()
  })
})
