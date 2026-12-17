// x-zeokeel-validations 的客户端执行（第 5.5.5 节、第 12.3.3 节）：只用于即时反馈，后端结果为准。
import {
  type Cel,
  type CelUser,
  type FieldTypes,
  toCelValue,
  usesServerOnlyFunction,
  type ValidationRule,
} from '@zeokeel/cel'
import type { ErrorObject } from 'ajv'
import { compositionFields } from './composition.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'

export interface RuleRunContext {
  mode: 'create' | 'update'
  data: Record<string, unknown>
  oldData?: Record<string, unknown>
  cel: Cel
  user: CelUser
  now: Date
  timeZone: string
}

const SERVER_ONLY_VARS = new Set(['ref', 'parent', 'children'])

/**
 * serverOnlyExpr 报告 CEL 表达式是否把 ref / parent / children 作为变量引用（ADR-062；与服务端
 * uimanifest.ServerOnlyExpr 一致的词法判断：跳过字符串字面量，前面（忽略空白）是 "." 的标识符为字段选择）。
 */
export function serverOnlyExpr(src: string): boolean {
  // 工作日函数只在服务端求值（ADR-090）
  if (usesServerOnlyFunction(src)) return true
  let prevDot = false
  for (let i = 0; i < src.length; ) {
    const c = src[i] as string
    if (c === '"' || c === "'") {
      // 跳过字符串（含转义）
      let j = i + 1
      while (j < src.length && src[j] !== c) j += src[j] === '\\' ? 2 : 1
      i = j + 1
      prevDot = false
    } else if (c === '.') {
      prevDot = true
      i++
    } else if (/\s/.test(c)) {
      i++
    } else if (/[A-Za-z_]/.test(c)) {
      let j = i + 1
      while (j < src.length && /[A-Za-z0-9_]/.test(src[j] as string)) j++
      if (!prevDot && SERVER_ONLY_VARS.has(src.slice(i, j))) return true
      prevDot = false
      i = j
    } else {
      prevDot = false
      i++
    }
  }
  return false
}

/**
 * 规则列表；serverOnly（引用 ref / parent / children，ADR-062）的规则界面不求值，以保存结果为准。
 * manifest 已标注 serverOnly；构建预览等直接取 DSL 的场景没有标注，按词法判断。
 */
const rulesOf = (v: unknown): ValidationRule[] =>
  Array.isArray(v)
    ? (v as Array<ValidationRule & { serverOnly?: boolean }>).filter(
        (r) =>
          r.serverOnly !== true &&
          !serverOnlyExpr(r.rule) &&
          !(typeof r.messageExpression === 'string' && serverOnlyExpr(r.messageExpression)),
      )
    : []

const pathOf = (fieldPath: string | undefined, fallback: string): string =>
  fieldPath ? `/${fieldPath.replace(/^\./, '').split('.').join('/')}` : fallback

function errorObject(instancePath: string, message: string, reason: string): ErrorObject {
  return { instancePath, message, keyword: 'x-zeokeel-validations', schemaPath: '', params: { reason } }
}

export function fieldTypes(schema: ObjectSchema): FieldTypes {
  const out: Record<string, NonNullable<ReturnType<typeof fieldsOf>[number]['type']>> = {}
  for (const f of fieldsOf(schema)) if (f.type) out[f.name] = f.type
  return out
}

const isEmpty = (v: unknown) => v === null || v === undefined || v === ''

/**
 * selfData 是提交后服务端记录的近似：表单中的 '' 提交时为 null（见 submit.ts），不出现在 self 中；
 * 但更新时未改动的 '' 不会提交，服务端保留原值 ""（服务端不把 "" 归一化为 NULL），仍出现在 self 中。
 */
function selfData(c: RuleRunContext): Record<string, unknown> {
  return Object.fromEntries(
    Object.entries(c.data).filter(
      ([k, v]) => !isEmpty(v) || (v === '' && c.mode === 'update' && c.oldData?.[k] === ''),
    ),
  )
}

/**
 * celErrors 执行对象级与字段级规则，返回失败项（instancePath 为 /<字段>，对象级无 fieldPath 时为空）。
 * 空值不出现在 self / oldSelf 中（第 5.15.1 节）；规则因访问空字段而求值出错时跳过（无论该字段是否必填，
 * 必填由"必填"单独报告），与服务端一致（第 5.5.5 节）。
 */
export function celErrors(schema: ObjectSchema, c: RuleRunContext): ErrorObject[] {
  const types = fieldTypes(schema)
  const out: ErrorObject[] = []
  const base = { mode: c.mode, user: c.user, now: c.now }
  const lines = compositionFields(schema)
  const data = selfData(c)
  // 组成明细逐行执行明细对象的规则：新行按 create，已保存的行按 update（oldSelf 为原行），路径加上 /<关系>/<行号>
  for (const l of lines) {
    const rows = Array.isArray(data[l.name]) ? (data[l.name] as unknown[]) : []
    delete data[l.name]
    const oldRows = c.oldData?.[l.name]
    const olds = new Map(
      (Array.isArray(oldRows) ? (oldRows as Array<Record<string, unknown>>) : [])
        .filter((r) => typeof r?.id === 'string')
        .map((r) => [r.id as string, r]),
    )
    rows.forEach((row, i) => {
      if (row === null || typeof row !== 'object') return
      const r = row as Record<string, unknown>
      const old = typeof r.id === 'string' ? olds.get(r.id) : undefined
      for (const e of celErrors(l.items, {
        ...c,
        mode: old ? 'update' : 'create',
        data: r,
        ...(old ? { oldData: old } : { oldData: undefined }),
      })) {
        out.push({ ...e, instancePath: `/${l.name}/${i}${e.instancePath}` })
      }
    })
  }
  for (const rule of rulesOf(schema['x-zeokeel-validations'])) {
    const r = c.cel.evaluateRule(rule, { ...base, self: data, oldSelf: c.oldData }, types)
    if (r.status === 'failed') out.push(errorObject(pathOf(r.fieldPath, ''), r.message, r.reason))
  }
  for (const [name, s] of Object.entries(schema.properties ?? {})) {
    const rules = rulesOf(s['x-zeokeel-validations'])
    // 字段级规则只在该字段有值时执行
    if (rules.length === 0 || !(name in data)) continue
    const v = data[name]
    const type = types[name]
    const old = c.oldData?.[name]
    for (const rule of rules) {
      const r = c.cel.evaluateRule(
        rule,
        {
          ...base,
          fieldLevel: true,
          self: toCelValue(type, v, c.timeZone),
          oldSelf: old === null || old === undefined ? undefined : toCelValue(type, old, c.timeZone),
        },
        {},
      )
      if (r.status === 'failed') out.push(errorObject(pathOf(r.fieldPath, `/${name}`), r.message, r.reason))
    }
  }
  return out
}
