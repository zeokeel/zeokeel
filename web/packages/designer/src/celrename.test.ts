import { describe, expect, it } from 'vitest'
import { renameCel } from './references.ts'

describe('renameCel（基于 AST 的字段改名）', () => {
  const r = (e: string, roots = ['self', 'oldSelf']) => renameCel(e, roots, 'amount', 'total')

  it('字符串字面量中的同名文本不被替换', () => {
    expect(r("self.amount > 0 && self.name != 'self.amount'")).toBe("self.total > 0 && self.name != 'self.amount'")
    expect(r('"oldSelf.amount" == self.label')).toBe('"oldSelf.amount" == self.label')
  })

  it('只替换根变量路径上的字段；保留空白与格式', () => {
    expect(r('has(self.amount)  &&  oldSelf.amount <= self.amount * 2')).toBe(
      'has(self.total)  &&  oldSelf.total <= self.total * 2',
    )
    expect(r('self.items.all(i, i.amount > 0)')).toBe('self.items.all(i, i.amount > 0)')
    expect(r('self.amounts + self.amount_x')).toBe('self.amounts + self.amount_x')
    expect(r('other.amount')).toBe('other.amount')
  })

  it('可选字段与下标访问', () => {
    expect(r('self.?amount.orValue(0)')).toBe('self.?total.orValue(0)')
    expect(r("self['amount'] > 1")).toBe("self['total'] > 1")
  })

  it('其他根变量（child、record）', () => {
    expect(r('child.amount > 0', ['child'])).toBe('child.total > 0')
    expect(r('record.amount > 0 && self.amount > 0', ['record'])).toBe('record.total > 0 && self.amount > 0')
  })

  it('解析失败时原样返回', () => {
    expect(r('self.amount >')).toBe('self.amount >')
  })
})
