// 新建、编辑、流转的提交逻辑（第 10.4.3 节、第 12.3.4 节）。
import { ApiError, isRecord } from '@zeokeel/api-client'
import type { Option } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { compositionOf, createLines, type LineMaps, linesFromRecord, serverPath, updateLines } from './composition.ts'
import { fieldAccess, type ObjectSchema } from './schema.ts'
import type { FormShapeOptions } from './uischema.ts'

type Rec = Record<string, unknown>

const SYSTEM = new Set([
  'id',
  'row_version',
  'created_at',
  'created_by',
  'updated_at',
  'updated_by',
  'owner_id',
  'deleted_at',
  'deleted_by',
])

/** toFormData：记录（get 的结果）→ 表单数据；expand 的 {id, title} 转为 ID，显示名放入 labels。 */
export function toFormData(schema: ObjectSchema, record: Rec): { data: Rec; labels: Record<string, Option[]> } {
  const data: Rec = {}
  const labels: Record<string, Option[]> = {}
  const props = schema.properties ?? {}
  for (const [k, v] of Object.entries(record)) {
    if (!(k in props) && !SYSTEM.has(k)) continue
    const items = compositionOf(props[k]) ? (props[k]?.items as ObjectSchema | undefined) : undefined
    if (items) {
      const r = linesFromRecord(k, items, v)
      data[k] = r.rows
      Object.assign(labels, r.labels)
    } else if (
      isRecord(v) &&
      typeof v.id === 'string' &&
      (props[k]?.format === 'uuid' || props[k]?.['x-zeokeel-ref'])
    ) {
      data[k] = v.id
      labels[k] = [{ value: v.id, label: typeof v.title === 'string' ? v.title : v.id }]
    } else if (Array.isArray(v) && v.some(isRecord)) {
      data[k] = v.map((x) => (isRecord(x) && typeof x.id === 'string' ? x.id : x))
      labels[k] = v.filter(isRecord).map((x) => ({ value: String(x.id), label: String(x.title ?? x.id) }))
    } else {
      data[k] = v
    }
  }
  return { data, labels }
}

function writable(schema: ObjectSchema, o: FormShapeOptions): string[] {
  const exclude = new Set(o.exclude ?? [])
  return Object.entries(schema.properties ?? {})
    .filter(
      ([name, s]) =>
        !exclude.has(name) && !SYSTEM.has(name) && s.readOnly !== true && fieldAccess(s, o.defaultAccess) === 'write',
    )
    .map(([name]) => name)
}

const empty = (v: unknown) => v === undefined || v === null || v === ''

/** createArgs：create 的输入，只含可写、非只读、非状态字段；省略空值。 */
export function createArgs(schema: ObjectSchema, data: Rec, o: FormShapeOptions = {}): Rec {
  const out: Rec = {}
  const maps: Record<string, number[]> = {}
  for (const k of writable(schema, o)) {
    const items = linesItems(schema, k)
    if (items) {
      const rows = rowsOf(data[k])
      if (rows.length > 0) out[k] = createLines(items, rows)
      maps[k] = rows.map((_, i) => i)
    } else if (!empty(data[k])) out[k] = data[k]
  }
  lastLineMaps = maps
  return out
}

/** 最近一次生成的提交参数中明细补丁的行号映射（classifySubmitError 据此把 "lines[i].字段" 定位回表单行）。 */
let lastLineMaps: LineMaps = {}

const rowsOf = (v: unknown): Rec[] => (Array.isArray(v) ? v.filter(isRecord) : [])

function linesItems(schema: ObjectSchema, k: string): ObjectSchema | undefined {
  const s = schema.properties?.[k]
  return compositionOf(s) ? (s?.items as ObjectSchema | undefined) : undefined
}

const same = (a: unknown, b: unknown): boolean => JSON.stringify(a ?? null) === JSON.stringify(b ?? null)

/** updateArgs：{id, row_version, ...修改过的字段}；清空的字段为 null。 */
export function updateArgs(schema: ObjectSchema, original: Rec, data: Rec, o: FormShapeOptions = {}): Rec {
  const out: Rec = { id: original.id, row_version: original.row_version }
  const maps: Record<string, number[]> = {}
  for (const k of writable(schema, o)) {
    const items = linesItems(schema, k)
    if (items) {
      const patch = updateLines(items, rowsOf(original[k]), rowsOf(data[k]))
      if (patch.items.length > 0) out[k] = patch.items
      maps[k] = patch.rowOf
      continue
    }
    if (same(original[k], data[k])) continue
    out[k] = empty(data[k]) ? null : data[k]
  }
  lastLineMaps = maps
  return out
}

/** overwriteArgs：用最新记录的 row_version 重新提交本人修改的字段（409 后的“覆盖”）。 */
export function overwriteArgs(args: Rec, latest: Rec): Rec {
  return { ...args, row_version: latest.row_version }
}

export type SubmitFailure =
  | { kind: 'conflict' }
  | { kind: 'locked' }
  | { kind: 'validation'; message: string; errors: ErrorObject[] }
  | { kind: 'other'; message: string }

/** classifySubmitError 把提交错误归类为 409 冲突、审批锁定、校验失败或其他。 */
export function classifySubmitError(e: unknown, maps: LineMaps = lastLineMaps): SubmitFailure {
  if (e instanceof ApiError) {
    if (e.code === 'conflict') return { kind: 'conflict' }
    if (e.code === 'record_locked') return { kind: 'locked' }
    if (e.code === 'validation_failed' || e.code === 'rule_violated' || e.code === 'invalid_input') {
      return {
        kind: 'validation',
        message: e.message,
        errors: e.fieldErrors.map((fe) => ({
          instancePath: fe.field ? serverPath(fe.field, maps) : '',
          message: fe.message,
          keyword: 'server',
          schemaPath: '',
          params: { reason: fe.reason },
        })),
      }
    }
    return { kind: 'other', message: e.message }
  }
  return { kind: 'other', message: e instanceof Error ? e.message : String(e) }
}

/** isPendingApproval：能力返回“已提交审批”（第 10.6.4 节）。 */
export function isPendingApproval(r: unknown): boolean {
  return isRecord(r) && r.status === 'pending_approval'
}
