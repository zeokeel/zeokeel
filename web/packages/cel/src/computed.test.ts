import { describe, expect, it } from 'vitest'
import { checkComputed, evaluateComputed } from './computed.ts'

describe('evaluateComputed', () => {
  it('变量为 double，支持三元与除法', () => {
    expect(evaluateComputed('budget > 0.0 ? spent / budget : 0.0', { budget: 200, spent: 50 })).toBe(0.25)
    expect(evaluateComputed('budget > 0.0 ? spent / budget : 0.0', { budget: 0, spent: 50 })).toBe(0)
  })
  it('整数形式的值也按 double 计算', () => {
    expect(evaluateComputed('a / b', { a: 1, b: 4 })).toBe(0.25)
  })
  it('缺少变量、除以零、结果不是数字时返回 null', () => {
    expect(evaluateComputed('a / b', { a: 1, b: 0 })).toBeNull()
    expect(evaluateComputed('a + c', { a: 1 })).toBeNull()
    expect(evaluateComputed('a > 1.0', { a: 2 })).toBeNull()
  })
  it('checkComputed 编译检查', () => {
    expect(checkComputed('a + b', ['a', 'b']).valid).toBe(true)
    expect(checkComputed('a + x', ['a']).valid).toBe(false)
  })
})
