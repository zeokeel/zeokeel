// 类型化的 CEL 环境（规格第 5.15 节），与后端 internal/expr 的 Decls 对应：
// self / child 按对象结构声明为消息类型，访问未声明的字段在编译期报错；user 为对象类型。
import { Environment, Optional } from '@marcbachmann/cel-js'
import { createCompiler, registerCompat } from './compat.ts'
import type { LogicalType } from './convert.ts'
import { celUserValue, registerLibrary } from './library.ts'
import type { OrgResolver } from './org.ts'

/** 记录中的一个字段（名称与逻辑类型，第 5.5.4 节）。 */
export interface RecordField {
  name: string
  type: LogicalType
}

/** 业务表的系统列（第 4.7 节）在 CEL 中可见的部分，同后端 expr.SystemFields。 */
export const SYSTEM_FIELDS: readonly RecordField[] = [
  { name: 'id', type: 'ref' },
  { name: 'created_at', type: 'datetime' },
  { name: 'created_by', type: 'user' },
  { name: 'updated_at', type: 'datetime' },
  { name: 'updated_by', type: 'user' },
  { name: 'owner_id', type: 'user' },
  { name: 'row_version', type: 'integer' },
  { name: 'deleted_at', type: 'datetime' },
  { name: 'deleted_by', type: 'user' },
]

/**
 * 变量声明（同后端 expr.Decls）：
 * - 公式 / 表单条件：{self}；守卫等条件：{self, input: true}；
 * - 对象级规则：{self, oldSelf}；字段级规则：{selfField, oldSelf}；
 * - 汇总过滤：{child}；结构未知：{dynSelf: true}；流程：{workflow: true}。
 * user、now 总是声明。
 */
export interface TypedDecls {
  self?: readonly RecordField[]
  selfField?: LogicalType
  dynSelf?: boolean
  oldSelf?: 'plain' | 'optional'
  child?: readonly RecordField[]
  input?: boolean
  workflow?: boolean
}

export interface TypedEnvOptions {
  /** 应用时区（today()、addDays()、daysBetween()）。 */
  timeZone: string
  org?: OrgResolver
}

/** 求值时的变量值（已按 toCelValue 转换；值为 NULL 的字段不出现）。 */
export interface Activation {
  self?: unknown
  /** 省略表示没有旧值；optional 声明时为 optional.none()。 */
  oldSelf?: unknown
  child?: unknown
  user?: unknown
  now: Date
  input?: unknown
  /** 流程变量：context、output、workflow、task、runtime、event。 */
  vars?: Readonly<Record<string, unknown>>
}

export type CheckResult = { valid: true; type?: string } | { valid: false; error: string }

/** 编译（语法、类型检查）错误。 */
export class CelCompileError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'CelCompileError'
  }
}

export interface TypedEnv {
  check(expr: string): CheckResult
  /** 求值；编译错误抛 CelCompileError，求值错误抛其他错误。 */
  evaluate(expr: string, act: Activation): unknown
}

/** 表达式源码长度上限（第 5.15.3 节）。 */
export const MAX_SOURCE_LENGTH = 2048

const USER_TYPE = 'zeokeel.User'
const WORKFLOW_VARS = ['context', 'output', 'workflow', 'task', 'runtime', 'event'] as const

/** 逻辑类型在 CEL 中的类型（第 5.5.4 节 "CEL 中的类型" 列）。 */
export function celTypeOf(t: LogicalType): string {
  switch (t) {
    case 'integer':
      return 'int'
    case 'decimal':
    case 'money':
    case 'percent':
      return 'double'
    case 'boolean':
      return 'bool'
    case 'date':
    case 'datetime':
      return 'google.protobuf.Timestamp'
    case 'multienum':
    case 'multiuser':
    case 'multiref':
    case 'multifile':
      return 'list<string>'
    case 'json':
      return 'map<string, dyn>'
    default:
      return 'string'
  }
}

/** valueEqual：CEL 值的深度相等（记录相等比较使用）。 */
export function valueEqual(a: unknown, b: unknown): boolean {
  if (a instanceof Date || b instanceof Date) {
    return a instanceof Date && b instanceof Date && a.getTime() === b.getTime()
  }
  if (Array.isArray(a) || Array.isArray(b)) {
    return Array.isArray(a) && Array.isArray(b) && a.length === b.length && a.every((x, i) => valueEqual(x, b[i]))
  }
  if (a !== null && b !== null && typeof a === 'object' && typeof b === 'object') {
    const ea = a instanceof Map ? [...a.entries()] : Object.entries(a)
    const mb = b instanceof Map ? b : new Map(Object.entries(b))
    return ea.length === mb.size && ea.every(([k, v]) => mb.has(k) && valueEqual(v, mb.get(k)))
  }
  return a === b
}

interface AstNode {
  op: string
  args: unknown
}
const isNode = (n: unknown): n is AstNode => n !== null && typeof n === 'object' && 'op' in n && 'args' in n

// cel-js 对消息类型上未声明字段的 has() 不报错；按 cel-go 语义在编译期拒绝
function unknownHasField(node: unknown, records: ReadonlyMap<string, ReadonlySet<string>>): string | undefined {
  if (Array.isArray(node)) {
    for (const x of node) {
      const r = unknownHasField(x, records)
      if (r) return r
    }
    return undefined
  }
  if (!isNode(node)) return undefined
  if (node.op === 'call' && Array.isArray(node.args) && node.args[0] === 'has') {
    const sel = (node.args[1] as unknown[] | undefined)?.[0]
    if (isNode(sel) && sel.op === '.' && Array.isArray(sel.args)) {
      const [target, field] = sel.args as [unknown, string]
      if (isNode(target) && target.op === 'id') {
        const fields = records.get(target.args as string)
        if (fields && !fields.has(field)) return `未定义的字段 ${String(target.args)}.${field}`
      }
    }
  }
  return unknownHasField(node.args, records)
}

const NUMERIC = new Set(['int', 'uint', 'double'])
const ORDERING = new Set(['<', '<=', '>', '>='])

// cel-js 允许 int 与 double 之间的大小比较；cel-go（平台配置）在类型检查时拒绝，这里按 cel-go 处理
function mixedNumericCompare(node: unknown): string | undefined {
  if (Array.isArray(node)) {
    for (const x of node) {
      const r = mixedNumericCompare(x)
      if (r) return r
    }
    return undefined
  }
  if (!isNode(node)) return undefined
  if (ORDERING.has(node.op) && Array.isArray(node.args)) {
    const [l, r] = (node.args as Array<{ checkedType?: unknown }>).map((a) => String(a?.checkedType))
    if (l && r && l !== r && NUMERIC.has(l) && NUMERIC.has(r)) return `没有匹配的重载：${l} ${node.op} ${r}`
  }
  return mixedNumericCompare(node.args)
}

/** createTypedEnv 按变量声明创建类型化环境（cel-js，enableOptionalTypes）。 */
export function createTypedEnv(d: TypedDecls, o: TypedEnvOptions): TypedEnv {
  let clock = new Date()
  const env = new Environment({ enableOptionalTypes: true, homogeneousAggregateLiterals: false })
  env.registerType(USER_TYPE, {
    fields: {
      id: 'string',
      roles: 'list<string>',
      departments: 'list<string>',
      primaryDepartment: 'string',
      level: 'int',
      company: 'string',
      companies: 'list<string>',
    },
  })
  env.registerVariable('user', USER_TYPE).registerVariable('now', 'google.protobuf.Timestamp')

  const records = new Map<string, ReadonlySet<string>>()
  const typeFields = new Map<string, ReadonlySet<string>>()
  const ctors = new Map<string, new (entries: Iterable<[string, unknown]>) => Map<string, unknown>>()
  const recordType = (name: string, fields: readonly RecordField[]): string => {
    // 记录值用 Map 子类表示：cel-js 只在顶层变量上把普通对象转换为消息类型，optional 内的值需要自行包装
    const Ctor = { [name]: class extends Map<string, unknown> {} }[name] as new (
      entries: Iterable<[string, unknown]>,
    ) => Map<string, unknown>
    ctors.set(name, Ctor)
    env.registerType(name, {
      ctor: Ctor,
      fields: Object.fromEntries(fields.map((f) => [f.name, celTypeOf(f.type)])),
    })
    env.registerOperator(`${name} == ${name}`, (a: unknown, b: unknown) => valueEqual(a, b))
    typeFields.set(name, new Set(fields.map((f) => f.name)))
    return name
  }
  const wrap = (type: string | undefined, v: unknown): unknown => {
    const Ctor = type ? ctors.get(type) : undefined
    if (!Ctor || v === null || typeof v !== 'object' || v instanceof Map || Array.isArray(v)) return v
    return new Ctor(Object.entries(v).filter(([, x]) => x !== null && x !== undefined))
  }

  let selfType: string | undefined
  if (d.self) {
    selfType = recordType('zeokeel.record', d.self)
    const names = new Set(d.self.map((f) => f.name))
    records.set('self', names)
    if (d.oldSelf === 'plain') records.set('oldSelf', names)
  } else if (d.selfField) {
    selfType = celTypeOf(d.selfField)
  } else if (d.dynSelf) {
    selfType = 'map<string, dyn>'
  }
  if (selfType) {
    env.registerVariable('self', selfType)
    if (d.oldSelf === 'plain') env.registerVariable('oldSelf', selfType)
    if (d.oldSelf === 'optional') env.registerVariable('oldSelf', `optional<${selfType}>`)
  }
  if (d.child) {
    env.registerVariable('child', recordType('zeokeel.child', d.child))
    records.set('child', new Set(d.child.map((f) => f.name)))
  }
  if (d.input || d.workflow) env.registerVariable('input', 'dyn')
  if (d.workflow) for (const n of WORKFLOW_VARS) env.registerVariable(n, 'dyn')
  registerLibrary(env, { timeZone: o.timeZone, now: () => clock, org: o.org, userType: USER_TYPE })
  registerCompat(env)
  const compile = createCompiler(env, {
    fieldsOf: (t) => typeFields.get(t),
    extraCheck: (ast) => unknownHasField(ast, records) ?? mixedNumericCompare(ast),
  })

  const check = (expr: string): CheckResult => {
    if (expr.length > MAX_SOURCE_LENGTH) return { valid: false, error: `表达式超过 ${MAX_SOURCE_LENGTH} 个字符` }
    const c = compile(expr)
    if (!c.ok) return { valid: false, error: c.error }
    return c.type === undefined ? { valid: true } : { valid: true, type: c.type }
  }

  return {
    check,
    evaluate(expr, act) {
      if (expr.length > MAX_SOURCE_LENGTH) throw new CelCompileError(`表达式超过 ${MAX_SOURCE_LENGTH} 个字符`)
      const c = compile(expr)
      if (!c.ok) throw new CelCompileError(c.error)
      clock = act.now
      const ctx: Record<string, unknown> = { user: celUserValue(act.user ?? {}), now: act.now }
      if (selfType && act.self !== undefined) ctx.self = wrap(selfType, act.self)
      if (d.oldSelf === 'optional') {
        ctx.oldSelf =
          act.oldSelf === undefined || act.oldSelf === null ? Optional.none() : Optional.of(wrap(selfType, act.oldSelf))
      } else if (d.oldSelf === 'plain' && act.oldSelf !== undefined) {
        ctx.oldSelf = wrap(selfType, act.oldSelf)
      }
      if (d.child) ctx.child = wrap('zeokeel.child', act.child ?? {})
      if (d.input || d.workflow) ctx.input = act.input ?? null
      if (d.workflow && act.vars) {
        for (const n of WORKFLOW_VARS) if (Object.hasOwn(act.vars, n)) ctx[n] = act.vars[n]
      }
      return c.run(ctx)
    },
  }
}
