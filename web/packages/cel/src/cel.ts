import { Environment, Optional } from '@marcbachmann/cel-js'
import { createCompiler, registerCompat } from './compat.ts'
import { type FieldTypes, toCelRecord } from './convert.ts'
import { celUserValue, registerLibrary } from './library.ts'
import type { OrgResolver } from './org.ts'
import { registerServerOnly, usesServerOnlyFunction } from './serveronly.ts'

/** CEL 中的 user 变量（第 5.15.1 节）。 */
export interface CelUser {
  id: string
  roles: string[]
  departments: string[]
  primaryDepartment?: string
  /** 职级（主岗位职级，ADR-070）；省略时为 0。 */
  level?: number | bigint
  /** 主公司（ADR-095）；没有时省略。 */
  company?: string
  /** 所属公司；省略时为空列表。 */
  companies?: string[]
}

export interface CelVars {
  self: unknown
  /** null / undefined 为 optional.none()，否则为 optional.of(值)。 */
  oldSelf?: unknown
  user: CelUser
  now: Date
  input?: unknown
}

/** x-zeokeel-validations 中的一条规则（第 5.5.5 节）。 */
export interface ValidationRule {
  rule: string
  message: string
  messageExpression?: string
  reason?: 'FieldValueInvalid' | 'FieldValueRequired' | 'FieldValueForbidden' | 'FieldValueDuplicate'
  fieldPath?: string
  optionalOldSelf?: boolean
  when?: 'create' | 'update' | 'always'
}

export interface RuleContext {
  mode: 'create' | 'update'
  /** JSON 表示的记录（或字段级规则中字段的值）。 */
  self: unknown
  /** 更新前的记录；新建时省略。 */
  oldSelf?: unknown
  user: CelUser
  now: Date
  /** 字段级规则：self 是字段的值（不是记录），访问其中缺失的键不按"空字段"跳过。 */
  fieldLevel?: boolean
}

export type RuleOutcome =
  | { status: 'skipped' }
  | { status: 'passed' }
  | { status: 'failed'; message: string; reason: NonNullable<ValidationRule['reason']>; fieldPath?: string }

export interface Cel {
  /** 求值；oldSelf 为 optional<dyn>。出错时抛出。 */
  evaluate(expr: string, vars: CelVars): unknown
  /** 求值并要求结果为 bool。 */
  evaluateBool(expr: string, vars: CelVars): boolean
  /** 只做语法与类型检查。 */
  check(expr: string): { valid: boolean; error?: string }
  /** 执行一条校验规则；types 为字段的逻辑类型，用于把 JSON 记录转换为 CEL 值。 */
  evaluateRule(rule: ValidationRule, ctx: RuleContext, types?: FieldTypes): RuleOutcome
}

export interface CelOptions {
  /** 应用时区（today()、addDays()、date 字段）。 */
  timeZone: string
  /** 组织关系（isSubordinateOf / inDepartment / deptUnder）；未提供时调用这些函数是求值错误。 */
  org?: OrgResolver
}

function baseEnv(oldSelfType: 'optional<dyn>' | 'dyn', opts: CelOptions, now: () => Date): Environment {
  const env = new Environment({ enableOptionalTypes: true, homogeneousAggregateLiterals: false })
    .registerVariable('self', 'dyn')
    .registerVariable('oldSelf', oldSelfType)
    .registerVariable('user', 'map')
    .registerVariable('now', 'google.protobuf.Timestamp')
    .registerVariable('input', 'dyn')
  return registerCompat(
    registerServerOnly(registerLibrary(env, { timeZone: opts.timeZone, now, org: opts.org, userType: 'map' })),
  )
}

interface AstLike {
  op?: string
  args?: unknown
}

/** isRecordVar 报告节点是否为记录变量：self、oldSelf 或 oldSelf.value()。 */
function isRecordVar(n: AstLike | undefined): boolean {
  if (!n) return false
  if (n.op === 'id') return n.args === 'self' || n.args === 'oldSelf'
  if (n.op === 'rcall' && Array.isArray(n.args)) {
    const [fn, target] = n.args as [unknown, AstLike | undefined]
    return fn === 'value' && target?.op === 'id' && target.args === 'oldSelf'
  }
  return false
}

/**
 * isNullFieldAccess 报告求值错误是否由访问记录（self / oldSelf）中值为空、因而不出现的字段引起
 * （与服务端 expr.IsRecordNullField 一致，第 5.5.5 节）。user 的缺失键、json 字段内部缺失的键不算。
 */
export function isNullFieldAccess(e: unknown): boolean {
  const err = e as { code?: string; node?: AstLike } | null
  if (err?.code !== 'no_such_key' || err.node?.op !== '.' || !Array.isArray(err.node.args)) return false
  return isRecordVar((err.node.args as [AstLike | undefined])[0])
}

// 去掉字符串字面量后判断表达式是否引用 oldSelf
function referencesOldSelf(expr: string): boolean {
  return hasIdentifier(stripStringLiterals(expr), 'oldSelf')
}

// stripStringLiterals 线性扫描去掉单/双引号与三引号字符串字面量（保留其余文本）。
function stripStringLiterals(expr: string): string {
  let out = ''
  let i = 0
  while (i < expr.length) {
    const ch = expr.charAt(i)
    if (ch !== '"' && ch !== "'") {
      out += ch
      i++
      continue
    }
    const triple = expr.startsWith(ch + ch + ch, i)
    let j = i + (triple ? 3 : 1)
    if (triple) {
      const close = ch + ch + ch
      while (j < expr.length && !expr.startsWith(close, j)) j++
      if (j < expr.length) j += 3
    } else {
      while (j < expr.length) {
        const c = expr.charAt(j)
        if (c === '\\') {
          j += 2
          continue
        }
        if (c === ch) {
          j++
          break
        }
        j++
      }
    }
    out += '""'
    i = Math.min(j, expr.length)
  }
  return out
}

function hasIdentifier(expr: string, name: string): boolean {
  let i = expr.indexOf(name)
  while (i >= 0) {
    const before = i === 0 ? '' : expr.charAt(i - 1)
    const after = expr.charAt(i + name.length)
    if (!/[A-Za-z0-9_]/.test(before) && !/[A-Za-z0-9_]/.test(after)) return true
    i = expr.indexOf(name, i + 1)
  }
  return false
}

export function createCel(opts: CelOptions): Cel {
  let clock: Date = new Date()
  const optEnv = baseEnv('optional<dyn>', opts, () => clock)
  const plainEnv = baseEnv('dyn', opts, () => clock)
  const compilers = new Map([
    [optEnv, createCompiler(optEnv)],
    [plainEnv, createCompiler(plainEnv)],
  ])
  const compile = (env: Environment, expr: string) => {
    const c = (compilers.get(env) as ReturnType<typeof createCompiler>)(expr)
    if (!c.ok) throw new TypeError(c.error)
    return c
  }

  const run = (env: Environment, expr: string, vars: CelVars, wrapOld: boolean): unknown => {
    const c = compile(env, expr)
    clock = vars.now
    const ctx: Record<string, unknown> = {
      self: vars.self,
      user: celUserValue(vars.user),
      now: vars.now,
      input: vars.input ?? null,
    }
    if (wrapOld) {
      ctx.oldSelf = vars.oldSelf === null || vars.oldSelf === undefined ? Optional.none() : Optional.of(vars.oldSelf)
    } else {
      ctx.oldSelf = vars.oldSelf ?? null
    }
    return c.run(ctx)
  }

  const evaluateBool = (env: Environment, expr: string, vars: CelVars, wrapOld: boolean): boolean => {
    const v = run(env, expr, vars, wrapOld)
    if (typeof v !== 'boolean') throw new TypeError(`表达式结果必须是 bool，实际为 ${typeof v}`)
    return v
  }

  return {
    evaluate: (expr, vars) => run(optEnv, expr, vars, true),
    evaluateBool: (expr, vars) => evaluateBool(optEnv, expr, vars, true),
    check(expr) {
      const c = (compilers.get(optEnv) as ReturnType<typeof createCompiler>)(expr)
      return c.ok ? { valid: true } : { valid: false, error: c.error }
    },
    evaluateRule(rule, ctx, types = {}) {
      const when = rule.when ?? 'always'
      if (when !== 'always' && when !== ctx.mode) return { status: 'skipped' }
      // 工作日函数只在服务端求值（ADR-090）：界面不判断，以保存结果为准
      if (usesServerOnlyFunction(rule.rule)) return { status: 'skipped' }
      const usesOld = referencesOldSelf(rule.rule)
      const optional = rule.optionalOldSelf === true
      if (usesOld && !optional && (ctx.mode === 'create' || ctx.oldSelf === null || ctx.oldSelf === undefined)) {
        return { status: 'skipped' }
      }
      const conv = (v: unknown): unknown =>
        v !== null && typeof v === 'object' && !Array.isArray(v)
          ? toCelRecord(v as Record<string, unknown>, types, opts.timeZone)
          : v
      const vars: CelVars = {
        self: conv(ctx.self),
        oldSelf: ctx.mode === 'update' ? conv(ctx.oldSelf) : undefined,
        user: ctx.user,
        now: ctx.now,
      }
      const env = optional ? optEnv : plainEnv
      let ok = false
      try {
        ok = evaluateBool(env, rule.rule, vars, optional)
      } catch (e) {
        // 访问值为空的字段导致的求值错误：跳过该规则（必填单独检查）；其他求值错误视为失败（第 5.5.5 节）
        if (!ctx.fieldLevel && isNullFieldAccess(e)) return { status: 'skipped' }
        console.warn('CEL 规则求值出错', rule.rule, e)
      }
      if (ok) return { status: 'passed' }
      let message = rule.message
      if (rule.messageExpression) {
        try {
          const m = run(env, rule.messageExpression, vars, optional)
          if (typeof m === 'string' && m !== '') message = m
        } catch {
          // 出错时使用 message
        }
      }
      const out: RuleOutcome = { status: 'failed', message, reason: rule.reason ?? 'FieldValueInvalid' }
      if (rule.fieldPath) out.fieldPath = rule.fieldPath
      return out
    },
  }
}
