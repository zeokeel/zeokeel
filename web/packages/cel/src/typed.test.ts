import { describe, expect, it } from 'vitest'
import { CelCompileError, celTypeOf, createTypedEnv, MAX_SOURCE_LENGTH, SYSTEM_FIELDS, valueEqual } from './typed.ts'

const now = new Date('2026-12-09T17:30:00Z')
const user = { id: 'u1', roles: ['sales'], departments: [] }

describe('createTypedEnv', () => {
  const env = createTypedEnv(
    { self: [...SYSTEM_FIELDS, { name: 'qty', type: 'integer' }], oldSelf: 'optional' },
    { timeZone: 'Asia/Shanghai' },
  )

  it('未声明字段的 has() 与 int/double 混合比较是编译错误', () => {
    expect(env.check('has(self.nope)').valid).toBe(false)
    expect(env.check('self.qty > 1.5').valid).toBe(false)
    expect(env.check('self.qty > 1').valid).toBe(true)
  })

  it('超过源码长度上限是编译错误', () => {
    expect(env.check(`'${'a'.repeat(MAX_SOURCE_LENGTH)}' != ''`).valid).toBe(false)
  })

  it('evaluate：编译错误抛 CelCompileError，求值错误抛其他错误', () => {
    expect(() => env.evaluate('has(self.nope)', { self: {}, user, now })).toThrow(CelCompileError)
    let err: unknown
    try {
      env.evaluate('self.qty > 1', { self: {}, user, now })
    } catch (e) {
      err = e
    }
    expect(err).toBeInstanceOf(Error)
    expect(err).not.toBeInstanceOf(CelCompileError)
  })

  it('optional oldSelf：省略时为 optional.none()', () => {
    const r = '!oldSelf.hasValue() || self.qty >= oldSelf.value().qty'
    expect(env.evaluate(r, { self: { qty: 1n }, user, now })).toBe(true)
    expect(env.evaluate(r, { self: { qty: 1n }, oldSelf: { qty: 2n }, user, now })).toBe(false)
  })

  it('user.hasRole 与 today()', () => {
    expect(env.evaluate("user.hasRole('sales')", { self: {}, user, now })).toBe(true)
    expect((env.evaluate('today()', { self: {}, user, now }) as Date).toISOString()).toBe('2026-12-09T16:00:00.000Z')
  })
})

describe('celTypeOf 与 valueEqual', () => {
  it('逻辑类型映射到 CEL 类型', () => {
    expect(celTypeOf('money')).toBe('double')
    expect(celTypeOf('date')).toBe('google.protobuf.Timestamp')
    expect(celTypeOf('multiuser')).toBe('list<string>')
    expect(celTypeOf('json')).toBe('map<string, dyn>')
    expect(celTypeOf('enum')).toBe('string')
  })

  it('深度相等：Map 与对象、日期、数组', () => {
    expect(valueEqual(new Map([['a', 1n]]), { a: 1n })).toBe(true)
    expect(valueEqual({ a: [new Date(0)] }, { a: [new Date(0)] })).toBe(true)
    expect(valueEqual({ a: 1n }, { a: 1n, b: 2n })).toBe(false)
  })
})
