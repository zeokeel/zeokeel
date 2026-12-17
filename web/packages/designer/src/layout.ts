// 画布节点位置的持久化：metadata.annotations["<api-group>/layout"]，值为 JSON 字符串
// {"<图>": {"<节点>": [x, y]}}（第 5.3.1 节）。只影响设计器的显示，平台不解释其内容。
import type { XY } from './relations.ts'
import type { YamlDoc } from './source.ts'
import { getAt, setAt } from './yamledit.ts'

/** 图的名称：Object 的状态机与关系图（节点 self 为对象自身）、Workflow 的各层任务列表、Approval 的步骤。 */
export type LayoutGraph = 'stateMachine' | 'relations' | 'approval' | 'workflow' | `workflow:${string}`

type Layout = Record<string, Record<string, [number, number]>>
interface Resource {
  apiVersion?: unknown
  metadata?: { annotations?: Record<string, unknown> }
}

const DEFAULT_GROUP = 'paas.example.com'

export function layoutKey(r: Resource): string {
  const v = typeof r.apiVersion === 'string' && r.apiVersion.includes('/') ? r.apiVersion : ''
  return `${v ? v.slice(0, v.indexOf('/')) : DEFAULT_GROUP}/layout`
}

function parse(raw: unknown): Layout {
  if (typeof raw !== 'string') return {}
  try {
    const v = JSON.parse(raw) as unknown
    return v && typeof v === 'object' && !Array.isArray(v) ? (v as Layout) : {}
  } catch {
    return {}
  }
}

function graphOf(layout: Layout, graph: string): Record<string, XY> {
  const g = layout[graph]
  const out: Record<string, XY> = {}
  if (!g || typeof g !== 'object') return out
  for (const [id, p] of Object.entries(g)) {
    if (Array.isArray(p) && p.length === 2 && typeof p[0] === 'number' && typeof p[1] === 'number') {
      out[id] = { x: p[0], y: p[1] }
    }
  }
  return out
}

/** readLayout 读取资源中保存的某个图的节点位置；内容损坏时视为没有。 */
export function readLayout(r: Resource, graph: LayoutGraph): Record<string, XY> {
  return graphOf(parse(r.metadata?.annotations?.[layoutKey(r)]), graph)
}

/** writeLayout 合并写入节点位置（取整）；keep 给出时丢弃不在其中的节点（已删除的状态、任务等）。 */
export function writeLayout(
  doc: YamlDoc,
  graph: LayoutGraph,
  positions: Readonly<Record<string, XY>>,
  keep?: readonly string[],
): void {
  const key = layoutKey({ apiVersion: getAt(doc, ['apiVersion']) })
  const path = ['metadata', 'annotations', key]
  const layout = parse(getAt(doc, path))
  const merged: Record<string, [number, number]> = {}
  const cur = graphOf(layout, graph)
  for (const [id, p] of Object.entries({ ...cur, ...positions })) {
    if (keep && !keep.includes(id)) continue
    merged[id] = [Math.round(p.x), Math.round(p.y)]
  }
  layout[graph] = merged
  setAt(doc, path, JSON.stringify(layout))
}

/** workflowGraph 返回流程某一层任务列表的图名：顶层为 workflow，嵌套层为 workflow:<路径>。 */
export function workflowGraph(listPath: readonly (string | number)[]): LayoutGraph {
  const rest = listPath.slice(1)
  return rest.length === 1 && rest[0] === 'do' ? 'workflow' : `workflow:${rest.join('.')}`
}

/** withLayout 用保存的位置覆盖自动布局（只取自动布局中存在的节点）。 */
export function withLayout(
  auto: Readonly<Record<string, XY>>,
  saved: Readonly<Record<string, XY>>,
): Record<string, XY> {
  const out: Record<string, XY> = {}
  for (const [id, p] of Object.entries(auto)) out[id] = saved[id] ?? p
  return out
}
