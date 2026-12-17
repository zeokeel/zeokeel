import { describe, expect, it } from 'vitest'
import { fromPercentInput, isDecimalString, normalizeDecimal, toPercentInput } from './decimal.ts'

describe('十进制字符串（decimal / money 的 JSON 表示，第 5.5.4 节）', () => {
  it('isDecimalString 与后端 pattern 一致', () => {
    expect(isDecimalString('123.45')).toBe(true)
    expect(isDecimalString('-1')).toBe(true)
    expect(isDecimalString('1.')).toBe(false)
    expect(isDecimalString('1e3')).toBe(false)
    expect(isDecimalString('')).toBe(false)
  })

  it('normalizeDecimal 去掉多余前导零，不经过 float64', () => {
    expect(normalizeDecimal('00012.50')).toBe('12.50')
    expect(normalizeDecimal('12345678901234567890.12')).toBe('12345678901234567890.12')
    expect(normalizeDecimal('-0.10')).toBe('-0.10')
    expect(normalizeDecimal(' 3 ')).toBe('3')
    expect(normalizeDecimal('abc')).toBeUndefined()
    expect(normalizeDecimal('')).toBeUndefined()
  })
})

describe('百分比（JSON 为 0–1 的小数，界面按百分数输入）', () => {
  it('toPercentInput 乘以 100 且消除二进制误差', () => {
    expect(toPercentInput(0.07)).toBe(7)
    expect(toPercentInput(0.125)).toBe(12.5)
    expect(toPercentInput(undefined)).toBeUndefined()
  })

  it('fromPercentInput 除以 100 且消除二进制误差', () => {
    expect(fromPercentInput(7)).toBe(0.07)
    expect(fromPercentInput(12.5)).toBe(0.125)
    expect(fromPercentInput(null)).toBeUndefined()
  })
})
