// View(tree) 按层懒加载（规格第 5.11 节、第 12.3.2 节，ADR-088）：根为上级为空的记录，子层为上级等于节点 id；
// 每加载一层，用一次 <obj>.aggregate 按上级分组计数，决定是否显示展开箭头。
import { idOf } from './ids.ts'

/** DSL View.spec.tree。 */
export interface TreeSpec {
  /** 同对象 ref：上级。 */
  parentField: string
  titleField?: string
  /** 右侧显示的列。 */
  columns?: string[]
  /** 初始自动展开的层数（0–3）。 */
  expandDepth?: number
  orderBy?: string
}

export const TREE_LEVEL_LIMIT = 200

/** levelQuery：一层子节点的 <obj>.query 参数（parent 省略为根层）。 */
export function levelQuery(
  spec: Pick<TreeSpec, 'parentField' | 'titleField' | 'orderBy'>,
  parent: string | undefined,
  base: unknown,
  fields: readonly string[],
): { fields: string[]; filter: unknown; sort: { field: string; dir: 'asc' }[]; limit: number } {
  const own =
    parent === undefined
      ? { field: spec.parentField, op: 'is_null' }
      : { field: spec.parentField, op: 'eq', value: parent }
  const sort = [spec.orderBy, spec.titleField]
    .filter((f, i, a): f is string => !!f && a.indexOf(f) === i)
    .map((field) => ({ field, dir: 'asc' as const }))
  const all = [...fields, spec.parentField, ...(spec.orderBy ? [spec.orderBy] : [])]
  return {
    fields: all.filter((f, i) => all.indexOf(f) === i),
    filter: base ? { and: [base, own] } : own,
    sort,
    limit: TREE_LEVEL_LIMIT,
  }
}

/** childCountArgs：一层节点各自的子节点数。 */
export function childCountArgs(parentField: string, ids: readonly string[]) {
  return {
    groupBy: [parentField],
    filter: { field: parentField, op: 'in', value: [...ids] },
    metrics: [{ fn: 'count' as const, as: 'n' }],
    limit: ids.length,
  }
}

/** childCounts：aggregate 结果 → 节点 id 到子节点数。 */
export function childCounts(items: readonly Record<string, unknown>[], parentField: string): Map<string, number> {
  const m = new Map<string, number>()
  for (const it of items) {
    const id = idOf(it[parentField])
    const n = Number(it.n)
    if (id && Number.isFinite(n)) m.set(id, n)
  }
  return m
}

export interface TreeRowRef {
  id: string
}

export type TreeRow =
  | {
      kind: 'node'
      id: string
      depth: number
      expandable: boolean
      expanded: boolean
      parent: string | undefined
      posInSet: number
      setSize: number
    }
  | { kind: 'loading'; id: string; depth: number; parent: string }
  | { kind: 'more'; id: string; depth: number; parent: string | undefined }

/**
 * visibleTreeRows：把已加载的各层与展开状态展平为显示行。levels 的键为上级 id（根层为 undefined）；
 * 展开但尚未加载的节点后面跟一行 "加载中"。
 */
export function visibleTreeRows(
  levels: ReadonlyMap<string | undefined, readonly TreeRowRef[]>,
  counts: ReadonlyMap<string, number>,
  expanded: ReadonlySet<string>,
  /** 还有更多记录未加载的层（上级 id，根层为 undefined）。 */
  more: ReadonlySet<string | undefined> = new Set(),
): TreeRow[] {
  const out: TreeRow[] = []
  const walk = (parent: string | undefined, depth: number, seen: Set<string>) => {
    const list = levels.get(parent) ?? []
    list.forEach((n, i) => {
      if (seen.has(n.id)) return
      const expandable = (counts.get(n.id) ?? 0) > 0
      const open = expandable && expanded.has(n.id)
      out.push({
        kind: 'node',
        id: n.id,
        depth,
        expandable,
        expanded: open,
        parent,
        posInSet: i + 1,
        setSize: list.length,
      })
      if (!open) return
      if (!levels.has(n.id)) {
        out.push({ kind: 'loading', id: `${n.id}:loading`, depth: depth + 1, parent: n.id })
        return
      }
      walk(n.id, depth + 1, new Set([...seen, n.id]))
    })
    if (more.has(parent)) out.push({ kind: 'more', id: `${parent ?? ''}:more`, depth, parent })
  }
  walk(undefined, 0, new Set())
  return out
}

/** autoExpand：新加载的一层（深度 depth）中按 expandDepth 应自动展开的节点（有子节点的）。 */
export function autoExpand(
  ids: readonly string[],
  counts: ReadonlyMap<string, number>,
  depth: number,
  expandDepth: number,
): Set<string> {
  if (depth >= expandDepth) return new Set()
  return new Set(ids.filter((id) => (counts.get(id) ?? 0) > 0))
}

export type TreeKeyAction = 'expand' | 'collapse' | 'first-child' | 'parent' | 'next' | 'prev' | 'open'

/** treeKeyAction：树形表格的键盘操作（WAI-ARIA treegrid）。 */
export function treeKeyAction(
  key: string,
  row: { expandable: boolean; expanded: boolean; depth: number },
): TreeKeyAction | undefined {
  switch (key) {
    case 'ArrowRight':
      if (!row.expandable) return undefined
      return row.expanded ? 'first-child' : 'expand'
    case 'ArrowLeft':
      if (row.expanded) return 'collapse'
      return row.depth > 0 ? 'parent' : undefined
    case 'ArrowDown':
      return 'next'
    case 'ArrowUp':
      return 'prev'
    case 'Enter':
      return 'open'
    default:
      return undefined
  }
}
