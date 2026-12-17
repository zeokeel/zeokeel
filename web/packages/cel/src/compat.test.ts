// cel-js 与 cel-go 的语义对齐（规格第 5.15.2 节 "函数语义补充"）：在执行器外层改写 / 拒绝表达式。
import { describe, expect, it } from 'vitest'
import { createCel } from './cel.ts'
import { CelCompileError, createTypedEnv, SYSTEM_FIELDS } from './typed.ts'

const now = new Date('2026-12-09T17:30:00Z')
const user = { id: 'u1', roles: [], departments: [] }
const env = createTypedEnv(
  {
    self: [
      ...SYSTEM_FIELDS,
      { name: 'qty', type: 'integer' },
      { name: 'name', type: 'text' },
      { name: 'customer', type: 'ref' },
    ],
    oldSelf: 'optional',
  },
  { timeZone: 'Asia/Shanghai' },
)
const ev = (expr: string, self: Record<string, unknown> = {}, oldSelf?: Record<string, unknown>) =>
  env.evaluate(expr, oldSelf ? { self, oldSelf, user, now } : { self, user, now })

describe('未启用的扩展库（ext.Strings 等）', () => {
  for (const e of [
    "'abc'.upperAscii()",
    "'ABC'.lowerAscii()",
    "'a,b'.split(',')",
    "'abc'.substring(1)",
    "' a '.trim()",
    "'abc'.indexOf('b')",
    "'abc'.lastIndexOf('b')",
    "['a', 'b'].join(',')",
    "b'ab'.hex()",
    "b'ab'.string()",
  ]) {
    it(`${e} 编译失败`, () => {
      expect(env.check(e).valid).toBe(false)
      expect(createCel({ timeZone: 'UTC' }).check(e).valid).toBe(false)
    })
  }
  it('标准字符串函数仍可用', () => {
    expect(env.check("'abc'.startsWith('a') && 'abc'.contains('b') && size('abc') == 3").valid).toBe(true)
  })
  it('内部保留名不能出现在用户表达式中', () => {
    expect(env.check("__zeokeel_strcmp('a', 'b') == 0").valid).toBe(false)
  })
})

describe('整数溢出（int64）', () => {
  it('取负、除法、取模、int(double) 溢出是求值错误', () => {
    expect(() => ev('-self.qty', { qty: -9223372036854775808n })).toThrow()
    expect(() => ev('-9223372036854775808 / -1')).toThrow()
    expect(() => ev('self.qty % -1 == 0', { qty: -9223372036854775808n })).toThrow()
    expect(() => ev('int(1e19)')).toThrow()
    expect(() => ev('int(-1e19)')).toThrow()
  })
  it('未溢出时结果不变', () => {
    expect(ev('-9223372036854775808 < 0')).toBe(true)
    expect(ev('-self.qty', { qty: 5n })).toBe(-5n)
    expect(ev('7 / -2')).toBe(-3n)
    expect(ev('7 % -2')).toBe(1n)
    expect(ev('int(-2.7)')).toBe(-2n)
    expect(ev('int(9.2e18)')).toBe(9200000000000000000n)
    expect(() => ev('1 / 0')).toThrow()
  })
})

describe('字符串比较按 Unicode 码点', () => {
  it('增补平面字符大于 BMP 私用区之后的字符', () => {
    expect(ev("'😀' > 'ﬁ'")).toBe(true)
    expect(ev("'ﬁ' < '😀'")).toBe(true)
    expect(ev("self.name >= 'ﬁ'", { name: '😀' })).toBe(true)
    expect(ev("'😀' <= 'ﬁ'")).toBe(false)
    expect(ev("'甲' < '乙'")).toBe(false)
    expect(ev("'ab' < 'abc'")).toBe(true)
  })
  it('createCel（dyn 变量）同样按码点比较', () => {
    const cel = createCel({ timeZone: 'UTC' })
    expect(cel.evaluate("'😀' > 'ﬁ'", { self: {}, user, now })).toBe(true)
  })
})

describe('时间戳范围（0001-01-01 至 9999-12-31）', () => {
  it('运算结果超出范围是求值错误', () => {
    expect(() => ev("timestamp('9999-12-31T23:59:59Z') + duration('1s')")).toThrow()
    expect(() => ev("timestamp('0001-01-01T00:00:00Z') - duration('1s')")).toThrow()
    expect(ev("timestamp('9999-12-31T23:59:58Z') + duration('1s') > now")).toBe(true)
  })
  it('int(timestamp) 为 Unix 秒', () => {
    expect(ev("int(timestamp('2026-01-01T00:00:00Z'))")).toBe(1767225600n)
    expect(ev("int(timestamp('1969-12-31T23:59:59.5Z'))")).toBe(-1n)
  })
})

describe('宏与 has()', () => {
  it('空列表字面量上的宏', () => {
    expect(ev('[].all(x, x > 0)')).toBe(true)
    expect(ev('[].exists(x, x > 0)')).toBe(false)
    expect(ev('[].exists_one(x, x > 0)')).toBe(false)
  })
  it('has() 的目标可以是任意表达式', () => {
    expect(ev("has({'a': 1}.a)")).toBe(true)
    expect(ev("has({'a': 1}.b)")).toBe(false)
    const r = '!oldSelf.hasValue() || !has(oldSelf.value().customer) || self.customer == oldSelf.value().customer'
    expect(ev(r, { customer: 'c1' }, { customer: 'c1' })).toBe(true)
    expect(ev(r, { customer: 'c2' }, { customer: 'c1' })).toBe(false)
    expect(ev(r, { customer: 'c2' }, {})).toBe(true)
  })
  it('has() 对记录类型的未声明字段仍是编译错误', () => {
    expect(env.check('oldSelf.hasValue() && has(oldSelf.value().nope)').valid).toBe(false)
    expect(() => ev('has(oldSelf.value().nope)')).toThrow(CelCompileError)
  })
  it('编译错误消息来自原表达式', () => {
    const r = env.check('[].all(x, x > 0) && nope')
    expect(r.valid).toBe(false)
  })
})

describe('dyn 操作数（结构未知的 self）', () => {
  const dyn = createTypedEnv({ dynSelf: true }, { timeZone: 'UTC' })
  const evd = (expr: string, self: Record<string, unknown>) => dyn.evaluate(expr, { self, user, now })

  it('两侧都是 dyn 的字符串比较按码点', () => {
    const s = { a: '😀', b: 'ﬁ' }
    expect(evd('self.a > self.b', s)).toBe(true)
    expect(evd('self.a >= self.b', s)).toBe(true)
    expect(evd('self.a < self.b', s)).toBe(false)
    expect(evd('self.a <= self.b', s)).toBe(false)
    expect(evd('self.a <= self.a', s)).toBe(true)
  })
  it('两侧都是 dyn 的非字符串比较保持标准语义', () => {
    expect(evd('self.a < self.b', { a: 1n, b: 2n })).toBe(true)
    expect(evd('self.a < self.b', { a: 1n, b: 1.5 })).toBe(true)
    expect(evd('self.a > self.b', { a: new Date(2), b: new Date(1) })).toBe(true)
    expect(() => evd('self.a < self.b', { a: 'x', b: 1n })).toThrow()
  })
  it('dyn 整数的取负、除法、取模做 int64 溢出检查', () => {
    const min = -9223372036854775808n
    expect(() => evd('-self.a', { a: min })).toThrow()
    expect(() => evd('self.a / self.b', { a: min, b: -1n })).toThrow()
    expect(() => evd('self.a % self.b', { a: min, b: -1n })).toThrow()
    expect(() => evd('self.a / self.b', { a: 1n, b: 0n })).toThrow()
  })
  it('dyn 运算未溢出时保持标准语义', () => {
    expect(evd('-self.a', { a: 5n })).toBe(-5n)
    expect(evd('-self.a', { a: 1.5 })).toBe(-1.5)
    expect(evd('self.a / self.b', { a: 7n, b: -2n })).toBe(-3n)
    expect(evd('self.a % self.b', { a: 7n, b: -2n })).toBe(1n)
    expect(evd('self.a / self.b', { a: 1.0, b: 4.0 })).toBe(0.25)
    expect(evd('self.a / self.b', { a: 1.0, b: 0.0 })).toBe(Number.POSITIVE_INFINITY)
  })
})

describe('整数字面量范围（与 cel-go 解析器一致）', () => {
  it('超出 int64 的字面量编译失败', () => {
    expect(env.check('9223372036854775808 > 0').valid).toBe(false)
    expect(env.check('-(9223372036854775808) < 0').valid).toBe(false)
    expect(env.check('[9223372036854775808]').valid).toBe(false)
    expect(env.check('-9223372036854775809 < 0').valid).toBe(false)
  })
  it('int64 边界字面量可用', () => {
    expect(env.check('9223372036854775807 > 0').valid).toBe(true)
    expect(env.check('-9223372036854775808 < 0').valid).toBe(true)
    expect(env.check('- 9223372036854775808 < 0').valid).toBe(true)
  })
})
