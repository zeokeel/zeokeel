import { describe, expect, it } from 'vitest'
import { formatCount, formatMoney } from './money.ts'

describe('formatMoney：金额统一格式（ADR-212）', () => {
  it('千分位 + 固定两位小数', () => {
    expect(formatMoney(50000, 'CNY')).toBe('¥50,000.00')
    expect(formatMoney(1234567.891, 'CNY')).toBe('¥1,234,567.89')
    expect(formatMoney(0, 'CNY')).toBe('¥0.00')
    expect(formatMoney(12.5, 'USD')).toBe('$12.50')
  })

  it('同一列小数位一致：0.082 与 0.0312 都是两位', () => {
    expect(formatMoney(0.082, 'CNY')).toBe('¥0.08')
    expect(formatMoney(0.0312, 'CNY')).toBe('¥0.03')
    expect(formatMoney(0.005, 'CNY')).toBe('¥0.01')
  })

  it('非零但不足一分显示 < ¥0.01，不显示成 ¥0.00', () => {
    expect(formatMoney(0.000312, 'CNY')).toBe('< ¥0.01')
    expect(formatMoney(-0.0001, 'CNY')).toBe('> -¥0.01')
  })

  it('负数符号在货币符号前', () => {
    expect(formatMoney(-1234.5, 'CNY')).toBe('-¥1,234.50')
  })

  it('接受十进制字符串；非法值显示 —', () => {
    expect(formatMoney('99999.999999', 'CNY')).toBe('¥100,000.00')
    expect(formatMoney('abc', 'CNY')).toBe('—')
    expect(formatMoney(Number.NaN, 'CNY')).toBe('—')
  })

  it('未知币种用代码加空格', () => {
    expect(formatMoney(10, 'HKD')).toBe('HKD 10.00')
  })

  it('单价最多 4 位小数、至少 2 位', () => {
    expect(formatMoney(2, 'CNY', { unitPrice: true })).toBe('¥2.00')
    expect(formatMoney(0.0015, 'CNY', { unitPrice: true })).toBe('¥0.0015')
    expect(formatMoney(12000.125, 'CNY', { unitPrice: true })).toBe('¥12,000.125')
  })
})

describe('formatCount：整数千分位', () => {
  it('千分位、截断小数、非法值 —', () => {
    expect(formatCount(1234567)).toBe('1,234,567')
    expect(formatCount(12.9)).toBe('12')
    expect(formatCount(-4500)).toBe('-4,500')
    expect(formatCount(Number.POSITIVE_INFINITY)).toBe('—')
  })
})
