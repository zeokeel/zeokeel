import { describe, expect, it } from 'vitest'
import { createCel, toCelRecord, type ValidationRule } from './index.ts'

const tz = 'Asia/Shanghai'
const user = { id: 'u1', roles: ['sales'], departments: ['d1'], primaryDepartment: 'd1' }
const now = new Date('2026-12-10T02:00:00Z')

describe('toCelRecord（第 5.15.1 节、第 5.5.4 节）', () => {
  it('值为 null / undefined 的字段不出现', () => {
    expect(toCelRecord({ a: 'x', b: null, c: undefined }, {}, tz)).toEqual({ a: 'x' })
  })

  it('按逻辑类型转换为 CEL 类型', () => {
    const out = toCelRecord(
      {
        n: 3,
        total: '1234.50',
        rate: 0.25,
        ok: true,
        day: '2026-12-10',
        at: '2026-12-10T02:00:00Z',
        tags: ['a'],
        name: 'x',
      },
      {
        n: 'integer',
        total: 'money',
        rate: 'percent',
        ok: 'boolean',
        day: 'date',
        at: 'datetime',
        tags: 'multienum',
        name: 'text',
      },
      tz,
    )
    expect(out.n).toBe(3n)
    expect(out.total).toBe(1234.5)
    expect(out.rate).toBe(0.25)
    expect(out.ok).toBe(true)
    // date 为应用时区当日 00:00
    expect((out.day as Date).toISOString()).toBe('2026-12-09T16:00:00.000Z')
    expect((out.at as Date).toISOString()).toBe('2026-12-10T02:00:00.000Z')
    expect(out.tags).toEqual(['a'])
    expect(out.name).toBe('x')
  })

  it('系统列 id、row_version、时间列按系统类型转换', () => {
    const out = toCelRecord({ id: 'r1', row_version: 3, updated_at: '2026-12-10T02:00:00Z' }, {}, tz)
    expect(out.row_version).toBe(3n)
    expect(out.updated_at).toBeInstanceOf(Date)
  })
})

describe('createCel', () => {
  const cel = createCel({ timeZone: tz })

  it('self、user、now 变量', () => {
    expect(cel.evaluate('self.name == "a" && "sales" in user.roles', { self: { name: 'a' }, user, now })).toBe(true)
    expect(cel.evaluate('now > timestamp("2026-01-01T00:00:00Z")', { self: {}, user, now })).toBe(true)
  })

  it('has() 判断字段是否有值；访问不存在的字段是求值错误', () => {
    const self = toCelRecord({ a: 'x', b: null }, {}, tz)
    expect(cel.evaluate('has(self.a) && !has(self.b)', { self, user, now })).toBe(true)
    expect(() => cel.evaluate('self.b == "x"', { self, user, now })).toThrow()
  })

  it('整数字段为 int，可与整数字面量比较', () => {
    const self = toCelRecord({ n: 5 }, { n: 'integer' }, tz)
    expect(cel.evaluate('self.n > 3', { self, user, now })).toBe(true)
  })

  it('oldSelf 声明为 optional<dyn>：hasValue() / value()', () => {
    expect(
      cel.evaluate('!oldSelf.hasValue() || self.n >= oldSelf.value().n', {
        self: { n: 1n },
        oldSelf: null,
        user,
        now,
      }),
    ).toBe(true)
    expect(
      cel.evaluate('!oldSelf.hasValue() || self.n >= oldSelf.value().n', {
        self: { n: 1n },
        oldSelf: { n: 2n },
        user,
        now,
      }),
    ).toBe(false)
  })

  it('平台函数：today、daysBetween、addDays、round、user.hasRole', () => {
    const vars = { self: {}, user, now }
    expect(cel.evaluate('today() == timestamp("2026-12-09T16:00:00Z")', vars)).toBe(true)
    expect(
      cel.evaluate('daysBetween(timestamp("2026-12-01T00:00:00Z"), timestamp("2026-12-10T12:00:00Z"))', vars),
    ).toBe(9n)
    expect(
      cel.evaluate('addDays(timestamp("2026-12-09T16:00:00Z"), 2) == timestamp("2026-12-11T16:00:00Z")', vars),
    ).toBe(true)
    expect(cel.evaluate('round(2.345, 2)', vars)).toBe(2.34)
    expect(cel.evaluate('round(2.355, 2)', vars)).toBe(2.36)
    expect(cel.evaluate('round(2.5, 0)', vars)).toBe(2)
    expect(cel.evaluate('user.hasRole("sales") && !user.hasRole("admin")', vars)).toBe(true)
  })

  it('evaluateBool：非 bool 结果报错', () => {
    expect(() => cel.evaluateBool('1 + 1', { self: {}, user, now })).toThrow(/bool/)
    expect(cel.evaluateBool('true', { self: {}, user, now })).toBe(true)
  })

  it('check：语法错误', () => {
    expect(cel.check('self.a ==').valid).toBe(false)
    expect(cel.check('self.a == 1').valid).toBe(true)
  })
})

describe('evaluateRule（第 5.5.5 节）', () => {
  const cel = createCel({ timeZone: tz })
  const base = { user, now }

  const rule = (r: Partial<ValidationRule>): ValidationRule => ({ rule: 'true', message: '失败', ...r })

  it('通过与失败', () => {
    expect(
      cel.evaluateRule(rule({ rule: 'self.n > 0' }), { ...base, mode: 'create', self: { n: 1 } }, { n: 'integer' }),
    ).toEqual({
      status: 'passed',
    })
    expect(
      cel.evaluateRule(
        rule({ rule: 'self.n > 0', reason: 'FieldValueInvalid', fieldPath: '.n' }),
        {
          ...base,
          mode: 'create',
          self: { n: 0 },
        },
        { n: 'integer' },
      ),
    ).toEqual({ status: 'failed', message: '失败', reason: 'FieldValueInvalid', fieldPath: '.n' })
  })

  it('求值出错视为失败', () => {
    expect(
      cel.evaluateRule(rule({ rule: 'self.n / 0 > 0' }), { ...base, mode: 'create', self: { n: 1 } }, { n: 'integer' })
        .status,
    ).toBe('failed')
    // user 不是记录，缺失键仍视为失败
    expect(cel.evaluateRule(rule({ rule: 'user.nope == "x"' }), { ...base, mode: 'create', self: {} }).status).toBe(
      'failed',
    )
    // 记录中 json 字段内部缺失的键不是"值为空的字段"
    expect(cel.evaluateRule(rule({ rule: 'self.m.k > 0' }), { ...base, mode: 'create', self: { m: {} } }).status).toBe(
      'failed',
    )
  })

  it('访问值为空（不出现）的字段导致求值出错时跳过该规则（与服务端一致）', () => {
    const ctx = { ...base, mode: 'create' as const, self: {} }
    expect(cel.evaluateRule(rule({ rule: 'self.missing > 0' }), ctx).status).toBe('skipped')
    expect(cel.evaluateRule(rule({ rule: 'self.n / 0 > 0' }), ctx).status).toBe('skipped')
    const upd = { ...base, mode: 'update' as const, self: { n: 1 }, oldSelf: {} }
    expect(cel.evaluateRule(rule({ rule: 'self.n >= oldSelf.n' }), upd, { n: 'integer' }).status).toBe('skipped')
    expect(
      cel.evaluateRule(
        rule({ rule: '!oldSelf.hasValue() || self.n >= oldSelf.value().n', optionalOldSelf: true }),
        upd,
        { n: 'integer' },
      ).status,
    ).toBe('skipped')
  })

  it('字段级规则（fieldLevel）中 self 是字段值，缺失键视为失败', () => {
    expect(
      cel.evaluateRule(rule({ rule: 'self.k > 0' }), { ...base, mode: 'create', self: {}, fieldLevel: true }).status,
    ).toBe('failed')
  })

  it('非 bool 结果视为失败', () => {
    expect(cel.evaluateRule(rule({ rule: '1' }), { ...base, mode: 'create', self: {} }).status).toBe('failed')
  })

  it('默认 reason 为 FieldValueInvalid', () => {
    const r = cel.evaluateRule(rule({ rule: 'false' }), { ...base, mode: 'create', self: {} })
    expect(r).toMatchObject({ reason: 'FieldValueInvalid' })
  })

  it('messageExpression 生成动态提示；出错或为空时用 message', () => {
    const ctx = { ...base, mode: 'create' as const, self: { n: 5 } }
    expect(
      cel.evaluateRule(rule({ rule: 'false', messageExpression: '"n=" + string(self.n)' }), ctx, { n: 'integer' }),
    ).toMatchObject({ message: 'n=5' })
    expect(cel.evaluateRule(rule({ rule: 'false', messageExpression: 'self.x' }), ctx)).toMatchObject({
      message: '失败',
    })
    expect(cel.evaluateRule(rule({ rule: 'false', messageExpression: '""' }), ctx)).toMatchObject({ message: '失败' })
  })

  it('when: create / update 只在对应模式执行', () => {
    expect(
      cel.evaluateRule(rule({ rule: 'false', when: 'create' }), { ...base, mode: 'update', self: {}, oldSelf: {} })
        .status,
    ).toBe('skipped')
    expect(
      cel.evaluateRule(rule({ rule: 'false', when: 'update' }), { ...base, mode: 'create', self: {} }).status,
    ).toBe('skipped')
    expect(
      cel.evaluateRule(rule({ rule: 'false', when: 'always' }), { ...base, mode: 'create', self: {} }).status,
    ).toBe('failed')
  })

  it('引用 oldSelf 的状态转换规则在新建时不执行（12.3.3）', () => {
    const r = rule({ rule: 'self.n >= oldSelf.n' })
    expect(cel.evaluateRule(r, { ...base, mode: 'create', self: { n: 1 } }, { n: 'integer' }).status).toBe('skipped')
    expect(
      cel.evaluateRule(r, { ...base, mode: 'update', self: { n: 1 }, oldSelf: { n: 2 } }, { n: 'integer' }).status,
    ).toBe('failed')
  })

  it('字符串字面量中的 oldSelf 不算引用', () => {
    const r = rule({ rule: '"oldSelf" != ""' })
    expect(cel.evaluateRule(r, { ...base, mode: 'create', self: {} }).status).toBe('passed')
  })

  it('optionalOldSelf: true 时新建也执行，oldSelf 为 optional', () => {
    const r = rule({ rule: '!oldSelf.hasValue() || self.n >= oldSelf.value().n', optionalOldSelf: true })
    expect(cel.evaluateRule(r, { ...base, mode: 'create', self: { n: 1 } }, { n: 'integer' }).status).toBe('passed')
    expect(
      cel.evaluateRule(r, { ...base, mode: 'update', self: { n: 1 }, oldSelf: { n: 2 } }, { n: 'integer' }).status,
    ).toBe('failed')
  })
})
