import { describe, expect, it } from 'vitest'
import { addDecimals } from './decimal.ts'

describe('addDecimals', () => {
  it('精确求和，不出现浮点误差', () => {
    expect(addDecimals(['0.1', '0.2'], 2)).toBe('0.30')
    expect(addDecimals(['1234567890123.45', '0.55'], 2)).toBe('1234567890124.00')
    expect(addDecimals([], 2)).toBe('0.00')
    expect(addDecimals(['-1.5', '0.25'], 2)).toBe('-1.25')
    expect(addDecimals(['3'], 0)).toBe('3')
  })
  it('超出位数按银行家舍入；不合法的值忽略', () => {
    expect(addDecimals(['0.125'], 2)).toBe('0.12')
    expect(addDecimals(['0.135'], 2)).toBe('0.14')
    expect(addDecimals(['abc', '1'], 2)).toBe('1.00')
  })
})
