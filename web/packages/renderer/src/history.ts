// 记录变更历史的显示模型（第 7.9 节、第 12.3.2 节 "历史时间线"）：
// 新建汇总为一条，隐藏系统字段，流转显示 DSL 标题，人员、部门、引用值换成显示名。
import { isEmptyValue } from '@zeokeel/api-client'
import type { StateMachineInfo } from './manifest.ts'
import { SYSTEM_COLUMNS } from './savedViews.ts'
import { type FieldMeta, fieldsOf, type ObjectSchema } from './schema.ts'

/** <obj>.history 的一项（后端 data/history_cap.go）。 */
export interface HistoryRaw {
  id: string
  at: string
  actor_id?: string
  action: string
  transition?: string | null
  changes?: Record<string, [unknown, unknown]> | null
}

export interface HistoryChangeLine {
  field: string
  title: string
  /** 字段元数据；未知字段时缺省（值原样显示）。 */
  meta?: FieldMeta
  old: unknown
  new: unknown
}

export interface HistoryItem {
  id: string
  at: string
  actorId?: string
  /** create：汇总为一行 "创建了记录"，明细可展开；change：逐字段 "旧 → 新"。 */
  kind: 'create' | 'change'
  action: string
  /** 流转时为 DSL 中的流转标题（无标题时为流转名）。 */
  transitionTitle?: string
  changes: HistoryChangeLine[]
}

export interface HistoryOptions {
  /** 负责人（owner_id）的显示名；只在转移负责人时出现。 */
  ownerTitle?: string
}

const OWNER_META = (title: string): FieldMeta => ({
  name: 'owner_id',
  title,
  type: 'user',
  access: 'read',
  required: false,
  readOnly: true,
  options: [],
  schema: { 'x-zeokeel-type': 'user' },
})

/** historyItems：后端历史 → 显示模型。 */
export function historyItems(
  raw: readonly HistoryRaw[],
  schema: ObjectSchema,
  sm?: StateMachineInfo,
  opts: HistoryOptions = {},
): HistoryItem[] {
  const fields = new Map(fieldsOf(schema).map((f) => [f.name, f]))
  const hidden = new Set(
    Object.entries(schema.properties ?? {}).flatMap(([k, s]) => (s['x-zeokeel-access'] === 'none' ? [k] : [])),
  )
  return raw.map((h) => {
    const create = h.action === 'create'
    const changes: HistoryChangeLine[] = []
    for (const [field, pair] of Object.entries(h.changes ?? {})) {
      const [o, n] = Array.isArray(pair) ? pair : [undefined, undefined]
      if (hidden.has(field)) continue
      if (isEmptyValue(o) && isEmptyValue(n)) continue
      if (SYSTEM_COLUMNS.has(field)) {
        if (field !== 'owner_id' || h.action !== 'assign') continue
        changes.push({
          field,
          title: opts.ownerTitle ?? field,
          meta: OWNER_META(opts.ownerTitle ?? field),
          old: o,
          new: n,
        })
        continue
      }
      const meta = fields.get(field)
      changes.push({ field, title: meta?.title ?? field, ...(meta ? { meta } : {}), old: o, new: n })
    }
    const tr = h.transition ?? undefined
    return {
      id: h.id,
      at: h.at,
      ...(h.actor_id ? { actorId: h.actor_id } : {}),
      kind: create ? 'create' : 'change',
      action: h.action,
      ...(tr ? { transitionTitle: sm?.transitions.find((x) => x.name === tr)?.title ?? tr } : {}),
      changes,
    }
  })
}

export interface HistoryLabelTargets {
  user: string[]
  department: string[]
  records: Array<{ object: string; app?: string; ids: string[] }>
}

const idsOf = (v: unknown): string[] =>
  typeof v === 'string' && v !== '' ? [v] : Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []

/** historyLabelTargets：需要解析显示名的 ID（操作人、人员、部门、引用记录）。 */
export function historyLabelTargets(items: readonly HistoryItem[]): HistoryLabelTargets {
  const user = new Set<string>()
  const department = new Set<string>()
  const records = new Map<string, { object: string; app?: string; ids: Set<string> }>()
  for (const h of items) {
    if (h.actorId) user.add(h.actorId)
    for (const c of h.changes) {
      const t = c.meta?.type
      const ids = [...idsOf(c.old), ...idsOf(c.new)]
      if (t === 'user' || t === 'multiuser') for (const id of ids) user.add(id)
      else if (t === 'department') for (const id of ids) department.add(id)
      else if (c.meta?.ref) {
        const key = `${c.meta.ref.app ?? ''}/${c.meta.ref.object}`
        let r = records.get(key)
        if (!r) {
          r = { object: c.meta.ref.object, ...(c.meta.ref.app ? { app: c.meta.ref.app } : {}), ids: new Set() }
          records.set(key, r)
        }
        for (const id of ids) r.ids.add(id)
      }
    }
  }
  return {
    user: [...user],
    department: [...department],
    records: [...records.values()].map((r) => ({ ...r, ids: [...r.ids] })),
  }
}

/** labelHistoryValue：人员、部门、引用字段的已知 ID 换成 {id, title}（formatValue 显示 title）。 */
export function labelHistoryValue(c: HistoryChangeLine, v: unknown, names: ReadonlyMap<string, string>): unknown {
  const t = c.meta?.type
  if (!(t === 'user' || t === 'multiuser' || t === 'department' || c.meta?.ref)) return v
  if (typeof v === 'string') {
    const title = names.get(v)
    return title === undefined ? v : { id: v, title }
  }
  if (Array.isArray(v)) return v.map((x) => (typeof x === 'string' ? (names.get(x) ?? x) : x)).join('、')
  return v
}
