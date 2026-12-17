import type { GroupItem, ShareItem } from '@zeokeel/api-client'

export interface HistoryEntry {
  id: string
  at: string
  actorId?: string
  action: string
  transition?: string
  changes: Array<{ field: string; old: unknown; new: unknown }>
}

interface RawHistory {
  id: string
  at: string
  actor_id?: string
  by?: { id: string } | null
  action: string
  transition?: string | null
  changes: Record<string, [unknown, unknown]> | Array<{ field: string; old?: unknown; new?: unknown }>
}

/** <obj>.history 的输出 → 列表（后端 data/history_cap.go：changes 为 {字段名: [旧, 新]}）。 */
export function historyEntries(out: { items: RawHistory[] }): HistoryEntry[] {
  return out.items.map((h) => {
    const changes = Array.isArray(h.changes)
      ? h.changes.map((c) => ({ field: c.field, old: c.old, new: c.new }))
      : Object.entries(h.changes ?? {}).map(([field, [o, n]]) => ({ field, old: o, new: n }))
    const actorId = h.actor_id ?? h.by?.id
    return {
      id: h.id,
      at: h.at,
      ...(actorId ? { actorId } : {}),
      action: h.action,
      ...(h.transition ? { transition: h.transition } : {}),
      changes,
    }
  })
}

/** platform.group.list 的项 → 用户组 ID → 名称。 */
export function groupNameMap(items: ReadonlyArray<Pick<GroupItem, 'id' | 'name'>>): Map<string, string> {
  return new Map(items.map((g) => [g.id, g.name]))
}

/** 共享对象（用户、用户组、部门）的显示名。 */
export function shareSubjectName(
  s: Pick<ShareItem, 'subject_type' | 'subject_id'>,
  names: Record<ShareItem['subject_type'], (id: string) => string>,
): string {
  return names[s.subject_type](s.subject_id)
}

/** 详情页关联区块 "新建" 的地址：新建页带上关联字段（?<字段>=<本记录 ID>），表单预填。 */
export function relatedCreatePath(objectPath: string, field: string, parentId: string): string {
  return `${objectPath}/new?${new URLSearchParams({ [field]: parentId }).toString()}`
}

/** 新建页地址中的预填值（空值忽略）；没有时为 undefined。 */
export function prefillFromSearch(search: URLSearchParams): Record<string, string> | undefined {
  const out: Record<string, string> = {}
  for (const [k, v] of search) if (v) out[k] = v
  return Object.keys(out).length > 0 ? out : undefined
}
