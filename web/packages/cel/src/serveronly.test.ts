import { describe, expect, it } from 'vitest'
import { createCel, SERVER_ONLY_FUNCTIONS, ServerOnlyError, usesServerOnlyFunction } from './index.ts'

const user = { id: 'u1', roles: [], departments: [] }
const now = new Date('2026-12-10T02:00:00Z')

describe('只在服务端求值的工作日函数（ADR-090）', () => {
  const cel = createCel({ timeZone: 'Asia/Shanghai' })

  it('列表包含五个工作日函数', () => {
    expect([...SERVER_ONLY_FUNCTIONS].sort()).toEqual(
      ['addWorkHours', 'addWorkdays', 'isWorkday', 'workHoursBetween', 'workdaysBetween'].sort(),
    )
  })

  it('检查阶段认识这些函数（两种参数个数），类型错误仍报错', () => {
    for (const src of [
      'isWorkday(now)',
      "isWorkday(now, 'cn')",
      'workdaysBetween(now, now) > 1',
      "workdaysBetween(now, now, 'cn') > 1",
      'addWorkdays(now, 3) > now',
      "addWorkHours(now, duration('4h')) > now",
      "workHoursBetween(now, now) > duration('1h')",
      "workHoursBetween(now, now, 'always') > duration('1h')",
    ]) {
      expect(cel.check(src), src).toEqual({ valid: true })
    }
    expect(cel.check("isWorkday('x')").valid).toBe(false)
  })

  it('求值时抛出 ServerOnlyError', () => {
    expect(() => cel.evaluate('isWorkday(now)', { self: {}, user, now })).toThrow(ServerOnlyError)
  })

  it('引用这些函数的校验规则在界面跳过', () => {
    const out = cel.evaluateRule(
      { rule: 'workdaysBetween(self.a, self.b) <= 5', message: '超过 5 个工作日' },
      { mode: 'create', self: { a: '2026-12-01', b: '2026-12-31' }, user, now },
      { a: 'date', b: 'date' },
    )
    expect(out).toEqual({ status: 'skipped' })
  })

  it('词法判断：跳过字段选择与字符串', () => {
    expect(usesServerOnlyFunction('workdaysBetween(self.a, self.b) > 3')).toBe(true)
    expect(usesServerOnlyFunction('self.isWorkday')).toBe(false)
    expect(usesServerOnlyFunction("'isWorkday(now)' == self.x")).toBe(false)
    expect(usesServerOnlyFunction('addDays(now, 1) > now')).toBe(false)
  })
})
