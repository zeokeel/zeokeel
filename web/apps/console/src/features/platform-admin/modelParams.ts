// 模型参数（ADR-520，第 21.15 节）：模型对话框 "模型参数" 表格的表单逻辑。每行一个参数名与值；
// 值是合法 JSON 时按 JSON（数字、布尔、对象、数组），否则按字符串；要传数字样子的字符串时加引号（"0.7"）。
// 规则与后端 contract.ValidateModelParams 一致：参数名格式、各协议的保留字段、最多 20 个、合计 8 KB。
import {
  type AssistantProvider,
  MAX_MODEL_PARAMS,
  MAX_MODEL_PARAMS_BYTES,
  MODEL_PARAM_KEY,
  reservedModelParams,
} from '@zeokeel/api-client'

export interface ParamRow {
  key: string
  /** 文本输入。 */
  value: string
}

export type ParamRowError = 'keyRequired' | 'keyInvalid' | 'duplicate' | 'reserved'
export type ParamsTotalError = 'tooMany' | 'tooLarge'

export function emptyParamRow(): ParamRow {
  return { key: '', value: '' }
}

/** 解析一个值：合法 JSON 按 JSON，否则按原文（去掉首尾空白）的字符串。 */
export function parseParamValue(text: string): unknown {
  const t = text.trim()
  if (t === '') return ''
  try {
    return JSON.parse(t) as unknown
  } catch {
    return t
  }
}

/** 值的显示文本：普通字符串原样显示；看起来像 JSON 的字符串加引号，保证 parseParamValue 能还原。 */
export function formatParamValue(v: unknown): string {
  if (typeof v === 'string') {
    if (v.trim() !== v) return JSON.stringify(v)
    return v !== '' && parseParamValue(v) !== v ? JSON.stringify(v) : v
  }
  return JSON.stringify(v)
}

/** 已保存的参数 → 表格行（按参数名排序）。 */
export function paramsToRows(p: Record<string, unknown> | null | undefined): ParamRow[] {
  if (!p) return []
  return Object.keys(p)
    .sort()
    .map((key) => ({ key, value: formatParamValue(p[key]) }))
}

const blank = (r: ParamRow) => r.key.trim() === '' && r.value.trim() === ''

/** 表格行 → 提交的参数；全空的行忽略，没有参数时为 null。 */
export function rowsToParams(rows: readonly ParamRow[]): Record<string, unknown> | null {
  const out: Record<string, unknown> = {}
  for (const r of rows) {
    if (blank(r)) continue
    out[r.key.trim()] = parseParamValue(r.value)
  }
  return Object.keys(out).length > 0 ? out : null
}

/** 每行的错误（与 rows 一一对应）；provider 为空时按全部协议的保留字段。 */
export function paramRowErrors(
  rows: readonly ParamRow[],
  provider: AssistantProvider | '',
): (ParamRowError | undefined)[] {
  const reserved = reservedModelParams(provider)
  const seen = new Set<string>()
  return rows.map((r) => {
    if (blank(r)) return undefined
    const k = r.key.trim()
    if (k === '') return 'keyRequired'
    if (!MODEL_PARAM_KEY.test(k)) return 'keyInvalid'
    if (seen.has(k)) return 'duplicate'
    seen.add(k)
    if (reserved.includes(k)) return 'reserved'
    return undefined
  })
}

/** 整体的错误：个数与 JSON 大小（按 UTF-8 字节）。 */
export function paramsTotalError(rows: readonly ParamRow[]): ParamsTotalError | undefined {
  const p = rowsToParams(rows)
  if (!p) return undefined
  if (Object.keys(p).length > MAX_MODEL_PARAMS) return 'tooMany'
  if (new TextEncoder().encode(JSON.stringify(p)).length > MAX_MODEL_PARAMS_BYTES) return 'tooLarge'
  return undefined
}

/** 键排序后的 JSON（比较参数是否改动：数据库 jsonb 会改变对象键的顺序）。 */
export function canonicalJson(v: unknown): string {
  if (Array.isArray(v)) return `[${v.map(canonicalJson).join(',')}]`
  if (v && typeof v === 'object') {
    const o = v as Record<string, unknown>
    return `{${Object.keys(o)
      .sort()
      .map((k) => `${JSON.stringify(k)}:${canonicalJson(o[k])}`)
      .join(',')}}`
  }
  return JSON.stringify(v)
}

/** 表格是否有任何错误。 */
export function paramsInvalid(rows: readonly ParamRow[], provider: AssistantProvider | ''): boolean {
  return paramRowErrors(rows, provider).some(Boolean) || paramsTotalError(rows) !== undefined
}
