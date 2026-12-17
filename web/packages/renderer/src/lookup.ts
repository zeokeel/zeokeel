// 带值（x-zeokeel-lookup，ADR-064，第 12.3.3 节）：选择关联记录后，把目标记录的字段预填到本记录（或明细行）中。
// 服务端在创建或 ref 改变时同样拷贝（请求中显式提供的值不覆盖），界面预填只是让用户提前看到并可修改。
import { isRecord } from '@zeokeel/api-client'
import { compositionFields, lookupOf } from './composition.ts'
import type { ObjectSchema } from './schema.ts'

type Rec = Record<string, unknown>
const empty = (v: unknown) => v === undefined || v === null || v === ''

export type LookupPath = ReadonlyArray<string | number>

export interface LookupFill {
  path: LookupPath
  /** 目标记录（或单据）的字段。 */
  field: string
  /** 明细行的行键：写入时按它找行（读取期间行可能被删除或移动）。 */
  row?: string
}

/** 一次读取：object / id 的记录用于 fills；parent 为 true 时取表单中的单据数据，不读取。 */
export interface LookupNeed {
  object: string
  id: string
  parent?: true
  fills: LookupFill[]
}

/** 行键：已保存的行为 id，新行为界面生成的 _key。 */
export const rowKey = (r: Rec): string => (typeof r.id === 'string' ? r.id : typeof r._key === 'string' ? r._key : '')

function needsFor(
  schema: ObjectSchema,
  prev: Rec | undefined,
  next: Rec,
  base: LookupPath,
  out: LookupNeed[],
  row?: string,
) {
  const fill = (name: string, field: string): LookupFill => ({
    path: [...base, name],
    field,
    ...(row ? { row } : {}),
  })
  for (const [name, s] of Object.entries(schema.properties ?? {})) {
    const l = lookupOf(s)
    if (!l) continue
    if (l.ref === 'parent') {
      // 新行（prev 为空）才从单据带值
      if (prev !== undefined) continue
      add(out, '', '', fill(name, l.field), true)
      continue
    }
    const ref = schema.properties?.[l.ref]
    const object = ref?.['x-zeokeel-ref']?.object
    const id = next[l.ref]
    if (!object || typeof id !== 'string' || id === '' || prev?.[l.ref] === id) continue
    add(out, object, id, fill(name, l.field))
  }
}

function add(out: LookupNeed[], object: string, id: string, fill: LookupFill, parent = false) {
  const hit = out.find((n) => n.object === object && n.id === id && !!n.parent === parent)
  if (hit) hit.fills.push(fill)
  else out.push({ object, id, ...(parent ? { parent: true as const } : {}), fills: [fill] })
}

/** lookupNeeds：数据从 prev 变为 next 时需要读取哪些记录、写入哪些位置（明细按行键对应前后的行）。 */
export function lookupNeeds(schema: ObjectSchema, prev: Rec, next: Rec): LookupNeed[] {
  const out: LookupNeed[] = []
  needsFor(schema, prev, next, [], out)
  for (const l of compositionFields(schema)) {
    const before = new Map(
      (Array.isArray(prev[l.name]) ? (prev[l.name] as unknown[]) : []).filter(isRecord).map((r) => [rowKey(r), r]),
    )
    const rows = Array.isArray(next[l.name]) ? (next[l.name] as unknown[]) : []
    rows.forEach((r, i) => {
      if (!isRecord(r)) return
      const k = rowKey(r)
      needsFor(l.items, k === '' ? undefined : before.get(k), r, [l.name, i], out, k || undefined)
    })
  }
  return out
}

/** 带值位置的稳定键：明细行用行键而不是行号（行可能被删除或移动）。 */
function autoKey(data: Rec, path: LookupPath): string {
  if (path.length === 3) {
    const rows = data[path[0] as string]
    const row = Array.isArray(rows) ? rows[path[1] as number] : undefined
    return `${path[0]}.${isRecord(row) ? rowKey(row) : path[1]}.${path[2]}`
  }
  return path.join('.')
}

/**
 * applyLookups：把 values（目标记录）中的字段写入 fills 指向的位置，返回新数据（不修改输入）。
 * 当前值为空、等于上次带出的值（auto）或等于 original 中的原值时才写入，用户自己输入的值不覆盖。auto 记录本次带出的值。
 */
export function applyLookups(
  data: Rec,
  fills: readonly LookupFill[],
  values: Rec,
  auto: Map<string, unknown>,
  original?: (path: LookupPath, row?: string) => unknown,
): Rec {
  let out = data
  for (const fl of fills) {
    const f = locate(out, fl)
    if (!f) continue
    const v = values[f.field]
    if (empty(v)) continue
    const key = autoKey(out, f.path)
    const cur = getAt(out, f.path)
    const untouched =
      empty(cur) ||
      (auto.has(key) && same(auto.get(key), cur)) ||
      (original !== undefined && same(original(f.path, f.row), cur))
    if (!untouched) continue
    out = setAt(out, f.path, v)
    auto.set(key, v)
  }
  return out
}

/** 按行键找到明细行当前的位置；行已删除时返回 undefined。 */
function locate(data: Rec, f: LookupFill): LookupFill | undefined {
  if (f.row === undefined || f.path.length !== 3) return f
  const rows = data[f.path[0] as string]
  if (!Array.isArray(rows)) return undefined
  const i = rows.findIndex((r) => isRecord(r) && rowKey(r) === f.row)
  return i < 0 ? undefined : { ...f, path: [f.path[0] as string, i, f.path[2] as string] }
}

const same = (a: unknown, b: unknown) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null)

function getAt(data: unknown, path: LookupPath): unknown {
  let cur: unknown = data
  for (const p of path) {
    if (cur === null || typeof cur !== 'object') return undefined
    cur = (cur as Record<string | number, unknown>)[p]
  }
  return cur
}

function setAt(data: Rec, path: LookupPath, v: unknown): Rec {
  const [head, ...rest] = path
  if (head === undefined) return data
  if (rest.length === 0) return { ...data, [head]: v }
  const child = data[head as string]
  if (Array.isArray(child)) {
    const i = rest[0] as number
    const copy = [...child]
    const row = isRecord(copy[i]) ? (copy[i] as Rec) : {}
    copy[i] = rest.length === 1 ? v : setAt(row, rest.slice(1), v)
    return { ...data, [head]: copy }
  }
  return { ...data, [head]: setAt(isRecord(child) ? child : {}, rest, v) }
}
