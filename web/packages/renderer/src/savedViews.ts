// 保存的视图（规格第 12.9 节）：表格上的个人筛选、排序、列设置。
// spec 中的字段一律用稳定 ID（fld_…）引用；界面状态用字段名。两者在这里互相转换。
import { isRecord, type SavedView, type SavedViewSaveInput, type SavedViewSpec } from '@zeokeel/api-client'
import { type FieldMeta, fieldsOf, type ObjectSchema } from './schema.ts'

export type { SavedView, SavedViewSaveInput, SavedViewSpec } from '@zeokeel/api-client'

/** 表格的界面状态：字段为字段名。filter 是保存的视图附加的过滤（与 View 的默认过滤 and 合并）。 */
export interface TableState {
  filter?: unknown
  sort: { field: string; dir: 'asc' | 'desc' }[]
  columns: { field: string; width?: number }[]
  pageSize?: number
}

/** 系统列（第 5.5 节）：没有稳定 ID，按名引用。 */
export const SYSTEM_COLUMNS: ReadonlySet<string> = new Set([
  'id',
  'created_at',
  'created_by',
  'updated_at',
  'updated_by',
  'owner_id',
  'row_version',
  'deleted_at',
  'deleted_by',
])
export const MAX_SAVED_VIEWS = 50
export const MAX_NAME_LENGTH = 64
export const MAX_PAGE_SIZE = 200
export const MAX_SPEC_BYTES = 16 * 1024

type Mapper = (field: string) => string | undefined

/** 当前用户可读字段的 名称 ↔ 稳定 ID 映射；ref 路径 `<ref>.<目标字段>` 只转换 ref 部分（目标对象字段不在本对象 schema 中）。 */
function mappers(schema: ObjectSchema): { toId: Mapper; toName: Mapper } {
  const byName = new Map<string, string>()
  const byId = new Map<string, string>()
  for (const f of fieldsOf(schema)) {
    if (!f.id) continue
    byName.set(f.name, f.id)
    byId.set(f.id, f.name)
  }
  const make =
    (m: Map<string, string>): Mapper =>
    (field) => {
      const dot = field.indexOf('.')
      const head = dot < 0 ? field : field.slice(0, dot)
      const rest = dot < 0 ? '' : field.slice(dot)
      if (SYSTEM_COLUMNS.has(head)) return rest ? undefined : head
      const mapped = m.get(head)
      return mapped === undefined ? undefined : mapped + rest
    }
  return { toId: make(byName), toName: make(byId) }
}

/** 转换过滤树中的字段；失效的条件被丢弃（onMiss 记录），空的组合节点一并丢弃。 */
function mapFilter(node: unknown, map: Mapper, onMiss: (field: string) => void): unknown {
  if (!isRecord(node)) return undefined
  if (typeof node.field === 'string') {
    const f = map(node.field)
    if (f === undefined) {
      onMiss(node.field)
      return undefined
    }
    return { ...node, field: f }
  }
  for (const k of ['and', 'or'] as const) {
    const list = node[k]
    if (Array.isArray(list)) {
      const kids = list.map((c) => mapFilter(c, map, onMiss)).filter((c) => c !== undefined)
      return kids.length > 0 ? { [k]: kids } : undefined
    }
  }
  if ('not' in node) {
    const kid = mapFilter(node.not, map, onMiss)
    return kid === undefined ? undefined : { not: kid }
  }
  return undefined
}

/** toSpec 把表格状态转换为保存的视图的 spec；引用不可读或不存在的字段时抛出错误。 */
export function toSpec(state: TableState, schema: ObjectSchema): SavedViewSpec {
  const { toId } = mappers(schema)
  const must = (field: string) => {
    const id = toId(field)
    if (id === undefined) throw new Error(`字段不可用：${field}`)
    return id
  }
  const out: SavedViewSpec = {}
  if (state.filter !== undefined) {
    out.filter = mapFilter(state.filter, toId, (f) => {
      throw new Error(`字段不可用：${f}`)
    })
  }
  out.sort = state.sort.map((s) => ({ field: must(s.field), desc: s.dir === 'desc' }))
  out.columns = state.columns.map((c) => ({
    field: must(c.field),
    ...(c.width !== undefined ? { width: c.width } : {}),
  }))
  if (state.pageSize !== undefined) out.pageSize = Math.min(state.pageSize, MAX_PAGE_SIZE)
  return out
}

/** fromSpec 把 spec 转换回表格状态；引用的字段已删除或当前用户不可读时忽略该项并标记 invalid（界面提示 "部分条件已失效"）。 */
export function fromSpec(spec: SavedViewSpec, schema: ObjectSchema): { state: TableState; invalid: boolean } {
  const { toName } = mappers(schema)
  let invalid = false
  const miss = () => {
    invalid = true
  }
  const state: TableState = { sort: [], columns: [] }
  if (spec.filter !== undefined) {
    const f = mapFilter(spec.filter, toName, miss)
    if (f !== undefined) state.filter = f
  }
  for (const s of spec.sort ?? []) {
    const field = toName(s.field)
    if (field === undefined) miss()
    else state.sort.push({ field, dir: s.desc ? 'desc' : 'asc' })
  }
  for (const c of spec.columns ?? []) {
    const field = toName(c.field)
    if (field === undefined) miss()
    else state.columns.push({ field, ...(c.width !== undefined ? { width: c.width } : {}) })
  }
  if (spec.pageSize !== undefined) state.pageSize = Math.min(spec.pageSize, MAX_PAGE_SIZE)
  return { state, invalid }
}

function isSavedView(v: unknown): v is SavedView {
  return (
    isRecord(v) &&
    typeof v.id === 'string' &&
    typeof v.object === 'string' &&
    typeof v.name === 'string' &&
    isRecord(v.spec)
  )
}

/** savedViewsFor 取对象（及所基于的 View）上的保存的视图，按名称排序；跳过结构不正确的项。 */
export function savedViewsFor(all: readonly unknown[] | undefined, object: string, baseView?: string): SavedView[] {
  return (all ?? [])
    .filter(isSavedView)
    .filter((v) => v.object === object && (v.baseView ?? undefined) === baseView)
    .sort((a, b) => a.name.localeCompare(b.name))
}

export function defaultSavedView(views: readonly SavedView[]): SavedView | undefined {
  return views.find((v) => v.isDefault)
}

export type SavedViewError = 'nameRequired' | 'nameTooLong' | 'nameTaken' | 'tooMany' | 'specTooLarge'

/** validateSavedView 在提交前按第 12.9 节的约束检查（后端仍会校验）；existing 为同一对象上的保存的视图。 */
export function validateSavedView(
  input: { id?: string; name: string; spec: SavedViewSpec },
  existing: readonly SavedView[],
): SavedViewError | undefined {
  const name = input.name.trim()
  if (name.length === 0) return 'nameRequired'
  if ([...name].length > MAX_NAME_LENGTH) return 'nameTooLong'
  if (existing.some((v) => v.name === name && v.id !== input.id)) return 'nameTaken'
  if (!input.id && existing.length >= MAX_SAVED_VIEWS) return 'tooMany'
  if (new TextEncoder().encode(JSON.stringify(input.spec)).length > MAX_SPEC_BYTES) return 'specTooLarge'
  return undefined
}

/** saveArgs 组装 <app>.view.save 的输入。 */
export function saveArgs(i: SavedViewSaveInput): SavedViewSaveInput {
  const out: SavedViewSaveInput = { object: i.object, name: i.name.trim(), spec: i.spec }
  if (i.id) out.id = i.id
  if (i.baseView) out.baseView = i.baseView
  if (i.isDefault !== undefined) out.isDefault = i.isDefault
  return out
}

/** 键排序后的 JSON（比较用）。 */
function canonical(v: unknown): string {
  return JSON.stringify(v, (_k, x: unknown) =>
    isRecord(x) ? Object.fromEntries(Object.entries(x).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))) : x,
  )
}

/** isDirty：当前表格状态与保存的视图的 spec 是否不同（决定是否显示 "保存"）。 */
export function isDirty(current: TableState, spec: SavedViewSpec, schema: ObjectSchema): boolean {
  try {
    return canonical(toSpec(current, schema)) !== canonical(spec)
  } catch {
    return true
  }
}

/** andFilters 用 and 合并多个过滤条件（第 7.2.1 节）；忽略空项，只有一项时原样返回。 */
export function andFilters(...nodes: unknown[]): unknown {
  const list = nodes.filter((n) => n !== undefined && n !== null)
  if (list.length === 0) return undefined
  if (list.length === 1) return list[0]
  return { and: list }
}

export interface ColumnLayout {
  columns: FieldMeta[]
  widths: Record<string, number>
}

/** layoutColumns：保存的视图的列设置（顺序、宽度）覆盖视图的列；不可读或不存在的字段跳过。 */
export function layoutColumns(
  all: readonly FieldMeta[],
  base: ColumnLayout,
  layout?: readonly { field: string; width?: number }[],
): ColumnLayout {
  if (!layout || layout.length === 0) return base
  const byName = new Map(all.map((f) => [f.name, f]))
  const columns: FieldMeta[] = []
  const widths = { ...base.widths }
  for (const c of layout) {
    const f = byName.get(c.field)
    if (!f) continue
    columns.push(f)
    if (c.width !== undefined) widths[c.field] = c.width
  }
  return { columns, widths }
}
