// 平台函数库（规格第 5.15.2 节），语义与后端 internal/expr/library.go 一致。
import type { Environment } from '@marcbachmann/cel-js'
import { calendarDay, zonedTime } from './convert.ts'
import type { OrgResolver } from './org.ts'

const DAY_MS = 86_400_000

/**
 * roundHalfEven：银行家舍入（half-even），保留 n 位小数（n 可为负）。
 * 以 x 的最短十进制表示为准做精确十进制舍入（同后端 round.go）。
 */
export function roundHalfEven(x: number, n: number): number {
  if (!Number.isFinite(x)) throw new RangeError('round：参数不是有限数')
  if (n < -308 || n > 308) throw new RangeError('round：小数位数超出范围')
  const s = String(x)
  const [mantRaw = '0', expRaw] = s.split('e')
  const neg = mantRaw.startsWith('-')
  const mant = neg ? mantRaw.slice(1) : mantRaw
  const [ip = '0', fp = ''] = mant.split('.')
  const digits = BigInt(ip + fp)
  const k = (expRaw ? Number(expRaw) : 0) - fp.length + n
  let q: bigint
  if (k >= 0) {
    q = digits * 10n ** BigInt(k)
  } else {
    const div = 10n ** BigInt(-k)
    q = digits / div
    const twice = (digits % div) * 2n
    if (twice > div || (twice === div && q % 2n === 1n)) q += 1n
  }
  const r = Number(`${neg ? '-' : ''}${q}e${-n}`)
  return r === 0 ? 0 : r
}

/** daysBetween：b 与 a 在时区中的日历日之差（b − a）。 */
export function daysBetween(a: Date, b: Date, timeZone: string): number {
  const da = calendarDay(a, timeZone)
  const db = calendarDay(b, timeZone)
  return Math.round((Date.UTC(db.year, db.month - 1, db.day) - Date.UTC(da.year, da.month - 1, da.day)) / DAY_MS)
}

/** addDays 允许的最大天数（绝对值），同后端 library.go。 */
export const MAX_ADD_DAYS = 1_000_000

/** addDays：在时区中给 t 加 n 个日历日，保持当地钟点；|n| > MAX_ADD_DAYS 时抛 RangeError。 */
export function addDays(t: Date, n: number, timeZone: string): Date {
  if (Math.abs(n) > MAX_ADD_DAYS) throw new RangeError('addDays：天数超出范围')
  const d = calendarDay(t, timeZone)
  const shifted = new Date(Date.UTC(d.year, d.month - 1, d.day + n))
  const ms = t.getTime() - zonedTime(d.year, d.month, d.day, 0, timeZone).getTime()
  return zonedTime(shifted.getUTCFullYear(), shifted.getUTCMonth() + 1, shifted.getUTCDate(), ms, timeZone)
}

export interface LibraryOptions {
  timeZone: string
  /** 当前时刻（today() 使用）。 */
  now: () => Date
  org?: OrgResolver | undefined
  /** user 变量的类型名（hasRole 的接收者类型）。 */
  userType: string
}

function rolesOf(u: unknown): unknown {
  if (u instanceof Map) return u.get('roles')
  return (u as { roles?: unknown } | null)?.roles
}

function requireOrg(org: OrgResolver | undefined): OrgResolver {
  if (!org) throw new Error('未提供组织数据，无法求值组织函数')
  return org
}

/** registerLibrary 在环境中注册平台函数。 */
// distinct 去重：标量按值比较（int 为 bigint），日期按时间戳，其余按 JSON 结构比较。
export function distinct(xs: readonly unknown[]): unknown[] {
  const seen = new Set<string>()
  const out: unknown[] = []
  for (const x of xs) {
    const k = distinctKey(x)
    if (seen.has(k)) continue
    seen.add(k)
    out.push(x)
  }
  return out
}

function distinctKey(x: unknown): string {
  if (typeof x === 'bigint') return `n:${x}`
  if (typeof x === 'number') return `n:${x}`
  if (x instanceof Date) return `t:${x.getTime()}`
  if (typeof x === 'string') return `s:${x}`
  return `j:${JSON.stringify(x, (_k, v: unknown) => (typeof v === 'bigint' ? `${v}n` : v))}`
}

export function registerLibrary(env: Environment, o: LibraryOptions): Environment {
  const tz = o.timeZone
  return (
    env
      .registerFunction('today(): google.protobuf.Timestamp', () => {
        const d = calendarDay(o.now(), tz)
        return zonedTime(d.year, d.month, d.day, 0, tz)
      })
      .registerFunction('daysBetween(google.protobuf.Timestamp, google.protobuf.Timestamp): int', (a: Date, b: Date) =>
        BigInt(daysBetween(a, b, tz)),
      )
      .registerFunction('addDays(google.protobuf.Timestamp, int): google.protobuf.Timestamp', (t: Date, n: bigint) => {
        // 先在 bigint 上判断，避免超大值转换为 number 时丢失精度
        if (n > BigInt(MAX_ADD_DAYS) || n < -BigInt(MAX_ADD_DAYS)) throw new RangeError('addDays：天数超出范围')
        return addDays(t, Number(n), tz)
      })
      .registerFunction('round(double, int): double', (x: number, n: bigint) => roundHalfEven(x, Number(n)))
      .registerFunction({
        name: 'hasRole',
        receiverType: o.userType,
        returnType: 'bool',
        params: [{ name: 'name', type: 'string' }],
        handler: (u: unknown, name: string) => {
          const roles = rolesOf(u)
          return Array.isArray(roles) && roles.includes(name)
        },
      })
      // 标准库的全局形式 matches(s, re)（cel-js 只提供成员形式）
      .registerFunction('matches(string, string): bool', (s: string, re: string) => new RegExp(re, 'u').test(s))
      // distinct(list)：去重并保留首次出现的顺序（与 Go 端 internal/expr/library.go 一致）
      .registerFunction('distinct(list): list', (xs: unknown[]) => distinct(xs))
      .registerFunction('isSubordinateOf(string, string): bool', (u: string, m: string) =>
        requireOrg(o.org).isSubordinateOf(u, m),
      )
      .registerFunction('inDepartment(string, string): bool', (u: string, d: string) =>
        requireOrg(o.org).inDepartment(u, d),
      )
      .registerFunction('deptUnder(string, string): bool', (d: string, a: string) => requireOrg(o.org).deptUnder(d, a))
  )
}

/** celUserValue 把 user 变量规范为 CEL 值：level 为 int（bigint），省略时为 0；companies 省略时为空列表（与后端一致）。 */
export function celUserValue(u: unknown): unknown {
  if (u === null || typeof u !== 'object' || u instanceof Map) return u
  const lv = (u as { level?: unknown }).level
  const cs = (u as { companies?: unknown }).companies
  return {
    ...u,
    level: typeof lv === 'bigint' ? lv : BigInt(Math.trunc(typeof lv === 'number' ? lv : 0)),
    companies: Array.isArray(cs) ? cs : [],
  }
}
