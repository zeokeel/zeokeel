// CEL 一致性测试（规格第 17.1 节）：与 Go 端（test/conformance/cel_test.go）读取同一组用例，结果必须一致。
// sql / sqlReject 只与后端有关，JS 侧忽略。
import { readdirSync, readFileSync } from 'node:fs'
import { Optional } from '@marcbachmann/cel-js'
import { describe, expect, it } from 'vitest'
import { parse } from 'yaml'
import { KNOWN_DIVERGENCES } from './conformance.ts'
import type { LogicalType } from './convert.ts'
import { toCelValue } from './convert.ts'
import { createStaticOrg } from './org.ts'
import { type Activation, CelCompileError, createTypedEnv, SYSTEM_FIELDS, type TypedDecls } from './typed.ts'

const dir = new URL('../../../../test/conformance/cel/', import.meta.url)
const load = (name: string): unknown => parse(readFileSync(new URL(name, dir), 'utf8'), { intAsBigInt: true })

interface UserSpec {
  id: string
  roles?: string[]
  departments?: string[]
  primaryDepartment?: string
  level?: bigint
  company?: string
  companies?: string[]
}
interface Fixtures {
  defaults: { tz: string; now: string; env: string; object: string; user: UserSpec }
  objects: Record<string, Record<string, { type: LogicalType }>>
  org: { managers: Record<string, string>; departments: Record<string, string>; members: Record<string, string[]> }
}
interface Case {
  name: string
  expr: string
  env?: string
  object?: string
  field?: string
  tz?: string
  now?: string
  user?: UserSpec
  self?: unknown
  oldSelf?: unknown
  child?: Record<string, unknown>
  input?: unknown
  vars?: Record<string, unknown>
  expect: Record<string, unknown>
}

const fx = load('fixtures.yaml') as Fixtures
const org = createStaticOrg(fx.org)
const files = readdirSync(dir)
  .filter((f) => f.endsWith('.cases.yaml'))
  .sort()
const cases: Array<Case & { file: string }> = files.flatMap((f) =>
  (load(f) as { cases: Case[] }).cases.map((c) => ({ ...c, file: f })),
)

type Outcome = { kind: 'compile' } | { kind: 'eval' } | { kind: 'value'; value: unknown }

function run(c: Case): Outcome {
  const envName = c.env ?? fx.defaults.env
  const objName = c.object ?? fx.defaults.object
  const obj = fx.objects[objName]
  if (!obj) throw new Error(`未知对象 ${objName}`)
  const fields = [...SYSTEM_FIELDS, ...Object.entries(obj).map(([name, f]) => ({ name, type: f.type }))]
  const types = Object.fromEntries(fields.map((f) => [f.name, f.type]))
  const tz = c.tz ?? fx.defaults.tz
  let d: TypedDecls
  let fieldType: LogicalType | undefined
  switch (envName) {
    case 'record':
      d = { self: fields }
      break
    case 'condition':
      d = { self: fields, input: true }
      break
    case 'rule':
      d = { self: fields, oldSelf: 'plain' }
      break
    case 'ruleOptional':
      d = { self: fields, oldSelf: 'optional' }
      break
    case 'field':
    case 'fieldOptional':
      fieldType = types[c.field ?? '']
      if (!fieldType) throw new Error(`未知字段 ${c.field}`)
      d = { selfField: fieldType, oldSelf: envName === 'field' ? 'plain' : 'optional' }
      break
    case 'rollup':
      d = { child: fields }
      break
    case 'dyn':
      d = { dynSelf: true }
      break
    case 'workflow':
      d = { workflow: true }
      break
    default:
      throw new Error(`未知 env ${envName}`)
  }
  const env = createTypedEnv(d, { timeZone: tz, org })
  const chk = env.check(c.expr)
  if (!chk.valid) return { kind: 'compile' }

  const conv = (v: unknown): unknown => {
    if (v === null || v === undefined) return undefined
    if (fieldType) return toCelValue(fieldType, v, tz)
    if (envName === 'dyn') return dropNulls(v)
    const out: Record<string, unknown> = {}
    for (const [k, x] of Object.entries(v as Record<string, unknown>)) {
      if (!(k in types)) throw new Error(`对象 ${objName} 没有字段 ${k}`)
      if (x !== null && x !== undefined) out[k] = toCelValue(types[k], x, tz)
    }
    return out
  }
  const u = c.user ?? fx.defaults.user
  const user: Record<string, unknown> = { id: u.id, roles: u.roles ?? [], departments: u.departments ?? [] }
  if (u.primaryDepartment) user.primaryDepartment = u.primaryDepartment
  if (u.level !== undefined) user.level = u.level
  user.companies = u.companies ?? []
  if (u.company) user.company = u.company
  const act: Activation = { user, now: new Date(c.now ?? fx.defaults.now) }
  if (c.input !== undefined) act.input = c.input
  if (c.vars) act.vars = c.vars
  let self = conv(c.self)
  if (self === undefined && !fieldType && envName !== 'workflow' && envName !== 'rollup') self = {}
  if (self !== undefined) act.self = self
  const old = conv(c.oldSelf)
  if (old !== undefined) act.oldSelf = old
  if (c.child !== undefined || envName === 'rollup') act.child = conv(c.child) ?? {}
  try {
    return { kind: 'value', value: env.evaluate(c.expr, act) }
  } catch (e) {
    if (e instanceof CelCompileError) return { kind: 'compile' }
    return { kind: 'eval' }
  }
}

// dyn 环境中，值为 null 的键不出现（第 5.15.1 节）
function dropNulls(v: unknown): unknown {
  if (v === null || typeof v !== 'object' || Array.isArray(v)) return v
  return Object.fromEntries(Object.entries(v).filter(([, x]) => x !== null && x !== undefined))
}

type Expected = { kind: 'compile' | 'eval' } | { kind: 'value'; value: unknown }

function typed(m: Record<string, unknown>): unknown {
  const [k, v] = Object.entries(m)[0] ?? []
  switch (k) {
    case 'bool':
    case 'string':
      return v
    case 'int':
      return BigInt(v as bigint)
    case 'double':
      return Number(v)
    case 'timestamp':
      return new Date(v as string)
    case 'null':
      return null
    case 'list':
      return (v as Record<string, unknown>[]).map(typed)
    case 'map':
      return Object.fromEntries(
        Object.entries(v as Record<string, Record<string, unknown>>).map(([a, b]) => [a, typed(b)]),
      )
  }
  throw new Error(`无法识别的期望值 ${k}`)
}

function expected(c: Case): Expected {
  const e = c.expect.error
  if (e === 'compile' || e === 'eval') return { kind: e }
  return { kind: 'value', value: typed(c.expect) }
}

function equal(got: unknown, want: unknown): boolean {
  if (want instanceof Date) return got instanceof Date && got.getTime() === want.getTime()
  if (typeof want === 'number')
    return typeof got === 'number' && (got === want || (Number.isNaN(got) && Number.isNaN(want)))
  if (typeof want === 'bigint') return typeof got === 'bigint' && got === want
  if (Array.isArray(want)) {
    return Array.isArray(got) && got.length === want.length && want.every((w, i) => equal(got[i], w))
  }
  if (want !== null && typeof want === 'object') {
    const g = got instanceof Map ? Object.fromEntries(got) : got
    if (g === null || typeof g !== 'object' || Array.isArray(g)) return false
    const wk = Object.keys(want)
    return (
      Object.keys(g).length === wk.length &&
      wk.every((k) => equal((g as Record<string, unknown>)[k], (want as Record<string, unknown>)[k]))
    )
  }
  return got === want
}

function agrees(o: Outcome, e: Expected): boolean {
  if (e.kind !== 'value') return o.kind === e.kind
  return o.kind === 'value' && equal(o.value, e.value)
}

const show = (o: Outcome): string =>
  o.kind === 'value'
    ? `${o.value instanceof Optional ? 'optional' : typeof o.value}:${String(o.value instanceof Date ? o.value.toISOString() : o.value)}`
    : o.kind

describe('CEL 一致性（test/conformance/cel，第 17.1 节）', () => {
  it('读取到全部用例，用例名唯一', () => {
    expect(files.length).toBeGreaterThanOrEqual(5)
    expect(cases.length).toBeGreaterThanOrEqual(369)
    expect(new Set(cases.map((c) => c.name)).size).toBe(cases.length)
  })

  it('已知差异清单中的用例都存在', () => {
    const names = new Set(cases.map((c) => c.name))
    for (const n of Object.keys(KNOWN_DIVERGENCES)) expect(names.has(n), n).toBe(true)
  })

  for (const c of cases) {
    const known = KNOWN_DIVERGENCES[c.name]
    it(`${c.file}/${c.name}${known ? '（已知差异）' : ''}`, () => {
      const o = run(c)
      const e = expected(c)
      if (known) {
        // 清单过期（cel-js 已与 Go 一致）时提醒移出清单
        expect(agrees(o, e), `已知差异已消失，请从 KNOWN_DIVERGENCES 移除：${c.name}`).toBe(false)
      } else {
        expect(
          agrees(o, e),
          `${c.expr} → ${show(o)}，期望 ${JSON.stringify(c.expect, (_k, v) => (typeof v === 'bigint' ? Number(v) : v))}`,
        ).toBe(true)
      }
    })
  }
})
