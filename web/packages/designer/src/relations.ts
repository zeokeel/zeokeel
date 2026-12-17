// 对象关系图（规格第 5.5.3 节 x-zeokeel-ref、第 5.5.9 节 relations）。
import type { ObjectResource } from '@zeokeel/schema-types'
import { fieldsOf } from './object.ts'
import type { ResourceEntry } from './source.ts'

export interface RelationNode {
  /** 对象名；跨应用时为 <app>/<对象>。 */
  id: string
  title: string
  fields: number
  /** 被引用但本应用中不存在（或跨应用）的对象。 */
  missing?: boolean
}

export interface RelationEdge {
  id: string
  /** 引用方（子对象）。 */
  source: string
  /** 被引用方（父对象）。 */
  target: string
  field: string
  kind: 'ref' | 'multiref' | 'relation'
  label: string
  onDelete?: string
  crossApp?: boolean
  /** 父对象中对应的反向关系名（spec.relations）。 */
  inverse?: string
  /** 反向关系引用的 ref 字段不存在。 */
  broken?: boolean
}

/** 关系图连线的文字："字段 [*]（删除时阻止）"；删除规则用业务语言（designer.relations.onDelete.*），未知规则原样显示。 */
export function relationEdgeLabel(
  e: Pick<RelationEdge, 'label' | 'kind' | 'onDelete'>,
  t: (key: string, opts?: { defaultValue?: string }) => string,
): string {
  const rule = e.onDelete ? t(`designer.relations.onDelete.${e.onDelete}`, { defaultValue: e.onDelete }) : ''
  return `${e.label}${e.kind === 'multiref' ? ' [*]' : ''}${rule ? `（${rule}）` : ''}`
}

export interface RelationGraph {
  nodes: RelationNode[]
  edges: RelationEdge[]
}

export function objectsOf(resources: readonly ResourceEntry[]): ObjectResource[] {
  return resources.filter((r) => r.kind === 'Object' && r.name).map((r) => r.value as unknown as ObjectResource)
}

/** relationGraph 由全部 Object 资源构造关系图。 */
export function relationGraph(resources: readonly ResourceEntry[]): RelationGraph {
  const objects = objectsOf(resources)
  const nodes: RelationNode[] = objects.map((o) => ({
    id: o.metadata.name,
    title: o.metadata.title ?? o.metadata.name,
    fields: Object.keys(o.spec?.schema?.properties ?? {}).length,
  }))
  const known = new Set(nodes.map((n) => n.id))
  const ensure = (id: string) => {
    if (known.has(id)) return
    known.add(id)
    nodes.push({ id, title: id, fields: 0, missing: true })
  }
  const edges: RelationEdge[] = []
  const covered = new Set<string>() // "<父>.<关系名>"
  // 反向关系索引：<子对象>.<字段> → [父对象, 关系名]
  const inverse = new Map<string, [string, string]>()
  for (const o of objects) {
    for (const [rel, r] of Object.entries(o.spec?.relations ?? {})) {
      if (r) inverse.set(`${r.object}.${r.field}`, [o.metadata.name, rel])
    }
  }
  for (const o of objects) {
    for (const f of fieldsOf(o)) {
      if (!f.ref) continue
      const target = f.refApp ? `${f.refApp}/${f.ref}` : f.ref
      ensure(target)
      const e: RelationEdge = {
        id: `${o.metadata.name}.${f.name}`,
        source: o.metadata.name,
        target,
        field: f.name,
        kind: f.type === 'multiref' ? 'multiref' : 'ref',
        label: f.title,
      }
      const od = f.schema['x-zeokeel-ref']?.onDelete
      if (od) e.onDelete = od
      if (f.refApp) e.crossApp = true
      const inv = inverse.get(`${o.metadata.name}.${f.name}`)
      if (inv && inv[0] === target) {
        e.inverse = inv[1]
        covered.add(`${inv[0]}.${inv[1]}`)
      }
      edges.push(e)
    }
  }
  for (const o of objects) {
    for (const [rel, r] of Object.entries(o.spec?.relations ?? {})) {
      if (!r || covered.has(`${o.metadata.name}.${rel}`)) continue
      ensure(r.object)
      edges.push({
        id: `${o.metadata.name}.relations.${rel}`,
        source: r.object,
        target: o.metadata.name,
        field: r.field,
        kind: 'relation',
        label: r.title ?? rel,
        broken: true,
      })
    }
  }
  return { nodes, edges }
}

export interface XY {
  x: number
  y: number
}

/** layered 简单分层布局：层号 = 从入度为 0 的节点出发的最长路径（忽略回边），同层纵向排列。 */
export function layered(
  ids: readonly string[],
  links: readonly (readonly [string, string])[],
  gap: XY = { x: 260, y: 120 },
  /** 关系图：同层按上游排序、以 0 为中心、奇数层错开半个行距（流程类图保持原样：同层从 0 开始向下排）。 */
  opts: { balanced?: boolean } = {},
): Record<string, XY> {
  const out = new Map<string, string[]>()
  const indeg = new Map<string, number>(ids.map((i) => [i, 0]))
  for (const [a, b] of links) {
    if (!indeg.has(a) || !indeg.has(b) || a === b) continue
    out.set(a, [...(out.get(a) ?? []), b])
    indeg.set(b, (indeg.get(b) ?? 0) + 1)
  }
  const layer = new Map<string, number>()
  const visiting = new Set<string>()
  const visit = (id: string, d: number) => {
    if (visiting.has(id)) return // 回边
    if ((layer.get(id) ?? -1) >= d) return
    layer.set(id, d)
    visiting.add(id)
    for (const n of out.get(id) ?? []) visit(n, d + 1)
    visiting.delete(id)
  }
  for (const id of ids) if ((indeg.get(id) ?? 0) === 0) visit(id, 0)
  for (const id of ids) if (!layer.has(id)) visit(id, 0)
  // 同层按已放置的上游节点的平均纵坐标排序（减少交叉），以 0 为中心排列；奇数层整体下移半个行距，
  // 使跨层连线（如 跟进记录 → 客户）的水平段从中间层节点的上方或下方经过，不穿过节点
  const byLayer = new Map<number, string[]>()
  for (const id of ids) {
    const l = layer.get(id) ?? 0
    byLayer.set(l, [...(byLayer.get(l) ?? []), id])
  }
  const parents = new Map<string, string[]>()
  for (const [a, b] of links) parents.set(b, [...(parents.get(b) ?? []), a])
  const pos: Record<string, XY> = {}
  for (const l of [...byLayer.keys()].sort((a, b) => a - b)) {
    const members = byLayer.get(l) ?? []
    const center = (id: string) => {
      const ys = (parents.get(id) ?? []).map((p) => pos[p]?.y).filter((y): y is number => y !== undefined)
      return ys.length > 0 ? ys.reduce((s, y) => s + y, 0) / ys.length : 0
    }
    if (!opts.balanced) {
      members.forEach((id, r) => {
        pos[id] = { x: l * gap.x, y: r * gap.y }
      })
      continue
    }
    const order = members.map((id, i) => ({ id, i, c: center(id) })).sort((a, b) => a.c - b.c || a.i - b.i)
    const shift = (l % 2) * (gap.y / 2)
    order.forEach(({ id }, r) => {
      pos[id] = { x: l * gap.x, y: (r - (order.length - 1) / 2) * gap.y + shift }
    })
  }
  return pos
}
