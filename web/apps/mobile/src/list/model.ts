// 移动端卡片式对象列表的数据（规格第 12.6 节；列与过滤同第 5.11 节、第 7.2 节）。

import {
  buildFilter,
  capabilityId,
  type FieldMeta,
  type FilterNode,
  fieldsOf,
  navEntries,
  objectSchema,
  queryArgs,
  siteBase,
  type UiManifest,
  type ViewDef,
  viewColumns,
} from '@zeokeel/renderer'
import type { StateMachineShape } from '@zeokeel/ui'

/** 卡片上除标题、状态外最多显示的字段数。 */
const CARD_FIELDS = 3
/** 每页条数：移动端屏幕小，取较小的页大小。 */
export const PAGE_SIZE = 20

/** desktopOnly：移动端不提供、只能在电脑上查看的视图（仪表盘、透视表、甘特图，第 12.6 节、ADR-088）。 */
export function desktopOnly(v: ViewDef | undefined): boolean {
  const t = v?.spec.type
  return t === 'dashboard' || t === 'pivot' || t === 'gantt'
}

export interface CardSpec {
  titleField?: string
  state?: FieldMeta
  /** 状态机（状态标签按位置配色，与桌面端相同，第 12.10.1 节）。 */
  stateMachine?: StateMachineShape
  fields: FieldMeta[]
}

/** cardSpec：卡片的标题字段、状态字段（状态机字段）与其余显示字段（视图列或自动生成的前几列）。 */
export function cardSpec(m: UiManifest, object: string, view?: ViewDef): CardSpec {
  const o = m.objects[object]
  const schema = objectSchema(m, object)
  const all = fieldsOf(schema)
  const titleField = o?.titleField && all.some((f) => f.name === o.titleField) ? o.titleField : undefined
  const smField = o?.stateMachine?.field
  const state = smField ? all.find((f) => f.name === smField) : undefined
  // 看板视图的卡片字段为 kanban.card（与桌面端看板卡片一致）
  const kanbanCard = view?.spec.type === 'kanban' ? view.spec.kanban?.card : undefined
  const { columns } = viewColumns(schema, kanbanCard ? { columns: kanbanCard } : view?.spec.table)
  const fields = columns.filter((f) => f.name !== titleField && f.name !== smField).slice(0, CARD_FIELDS)
  const out: CardSpec = { fields }
  if (titleField) out.titleField = titleField
  if (state) out.state = state
  if (state && o?.stateMachine) out.stateMachine = o.stateMachine
  return out
}

/** recordTitle：记录显示名（第 5.5.9 节 titleField），缺失时为记录 ID。 */
export function recordTitle(m: UiManifest, object: string, row: Record<string, unknown>): string {
  const tf = m.objects[object]?.titleField
  const v = tf ? row[tf] : undefined
  return typeof v === 'string' && v !== '' ? v : String(row.id ?? '')
}

const FILTERABLE = new Set(['enum', 'multienum', 'boolean'])

/** filterFields：筛选面板的字段——视图的 quickFilters；没有时为可读的枚举、多选与布尔字段。 */
export function filterFields(m: UiManifest, object: string, view?: ViewDef): FieldMeta[] {
  const all = fieldsOf(objectSchema(m, object))
  const quick = view?.spec.table?.quickFilters
  if (quick && quick.length > 0) {
    return quick.map((n) => all.find((f) => f.name === n)).filter((f): f is FieldMeta => f !== undefined)
  }
  return all.filter((f) => f.type !== undefined && FILTERABLE.has(f.type))
}

export interface ListRequestInput {
  app: string
  m: UiManifest
  object: string
  view?: ViewDef
  /** 搜索关键字：按标题字段 contains。 */
  search?: string
  /** 筛选面板的值（字段名 → 值），同桌面端快捷筛选。 */
  filters?: Record<string, unknown>
  cursor?: string
  /** 看板分段：只取分组字段等于该值的记录（null 为空值）。 */
  group?: { field: string; value: string | null }
}

/** scopeFilter：视图过滤 AND 筛选面板 AND 搜索（按标题字段 contains），平铺在同一层 and 中。 */
function scopeNodes(i: ListRequestInput): FilterNode[] {
  const card = cardSpec(i.m, i.object, i.view)
  const all = fieldsOf(objectSchema(i.m, i.object))
  const quick: Record<string, unknown> = { ...(i.filters ?? {}) }
  const base = buildFilter({ base: i.view?.spec.filter, quick, fields: all })
  const q = i.search?.trim()
  const searchNode = q && card.titleField ? { field: card.titleField, op: 'contains', value: q } : undefined
  // 搜索条件与其余条件 AND 在同一层（buildFilter 只有一个条件时不包 and）
  const nodes: FilterNode[] = []
  if (base) nodes.push(...('and' in base ? base.and : [base]))
  if (searchNode) nodes.push(searchNode)
  return nodes
}

const andOf = (nodes: FilterNode[]): FilterNode | undefined =>
  nodes.length === 0 ? undefined : nodes.length === 1 ? nodes[0] : { and: nodes }

/** listRequest：一页卡片数据的能力与参数（<obj>.query）。 */
export function listRequest(i: ListRequestInput): { capability: string; args: Record<string, unknown> } {
  const card = cardSpec(i.m, i.object, i.view)
  const names = ['id', card.titleField, card.state?.name, ...card.fields.map((f) => f.name)].filter(
    (n): n is string => typeof n === 'string',
  )
  const fields = [...new Set(names)]
  const nodes = scopeNodes(i)
  if (i.group) {
    nodes.push(
      i.group.value === null
        ? { field: i.group.field, op: 'is_null' }
        : { field: i.group.field, op: 'eq', value: i.group.value },
    )
  }
  const filter = andOf(nodes)
  const args = queryArgs({
    fields,
    expand: card.fields.filter((f) => f.type === 'ref').map((f) => f.name),
    limit: PAGE_SIZE,
    ...(filter ? { filter } : {}),
    ...(i.view?.spec.sort ? { sort: i.view.spec.sort.map((s) => ({ field: s.field, dir: s.dir ?? 'asc' })) } : {}),
    ...(i.cursor ? { cursor: i.cursor } : {}),
  })
  return { capability: capabilityId(i.app, i.object, 'query'), args }
}

export interface KanbanGroups {
  field: FieldMeta
  /** 分段：枚举顺序；非状态机字段最后有一个空值分段（value = null）。 */
  groups: { value: string | null; title?: string }[]
}

/**
 * kanbanGroups：看板视图在移动端按分组字段分段显示（第 12.6 节：移动端不提供看板，以分段卡片列表代替），
 * groupBy 缺省为状态机字段；分组字段不是可读枚举时返回 undefined（按普通列表显示）。
 */
export function kanbanGroups(m: UiManifest, view: ViewDef | undefined): KanbanGroups | undefined {
  if (view?.spec.type !== 'kanban') return undefined
  const o = m.objects[view.spec.object]
  const name = view.spec.kanban?.groupBy ?? o?.stateMachine?.field
  const field = name ? fieldsOf(objectSchema(m, view.spec.object)).find((f) => f.name === name) : undefined
  if (!field || field.options.length === 0) return undefined
  const groups: KanbanGroups['groups'] = field.options.map((x) => ({ value: x.value, title: x.title }))
  if (name !== o?.stateMachine?.field) groups.push({ value: null })
  return { field, groups }
}

/** kanbanCountRequest：各分段的记录数（<obj>.aggregate 按分组字段 count，条件同列表）。 */
export function kanbanCountRequest(i: ListRequestInput): { capability: string; args: Record<string, unknown> } {
  const g = kanbanGroups(i.m, i.view)
  const filter = andOf(scopeNodes(i))
  return {
    capability: capabilityId(i.app, i.object, 'aggregate'),
    args: {
      groupBy: g ? [g.field.name] : [],
      metrics: [{ fn: 'count', as: 'n' }],
      ...(filter ? { filter } : {}),
    },
  }
}

/** desktopHref：移动端不提供的页面（仪表盘等）在桌面站点的地址；路由内路径即站点路径（不带 /m）。 */
export function desktopHref(pathname: string, search = ''): string {
  return `${pathname}${search}`
}

/**
 * desktopChoiceHref：手机上 "打开桌面版" 的地址——追加 desktop=1，后端据此不再把手机转回移动端，
 * 并记入会话（第 12.12.5 节）。复制给电脑的链接不带它。
 */
export function desktopChoiceHref(href: string): string {
  const hash = href.indexOf('#')
  const base = hash < 0 ? href : href.slice(0, hash)
  const frag = hash < 0 ? '' : href.slice(hash)
  const [, query = ''] = base.split('?')
  if (query.split('&').some((kv) => kv.split('=')[0] === 'desktop')) return href
  return `${base}${base.includes('?') ? '&' : '?'}desktop=1${frag}`
}

export interface MobileNavItem {
  key: string
  label?: string
  to: string
  builtin?: 'my_tasks' | 'my_approvals' | 'notifications'
  /** 所属分组的显示名（Navigation 的分组在移动端平铺显示）。 */
  group?: string
}

/** mobileNav：Navigation（第 5.12 节）→ 移动端应用首页的入口列表。仪表盘视图不在移动端提供（第 12.6 节）。 */
export function mobileNav(app: string, m: UiManifest, base: string = siteBase(app)): MobileNavItem[] {
  const out: MobileNavItem[] = []
  const walk = (entries: ReturnType<typeof navEntries>, group?: string) => {
    for (const e of entries) {
      if (e.children) {
        walk(e.children, e.label ?? group)
        continue
      }
      const item = toMobile(base, m, e)
      if (!item) continue
      if (group) item.group = group
      out.push(item)
    }
  }
  walk(navEntries(app, m, base))
  return out
}

function toMobile(base: string, m: UiManifest, e: ReturnType<typeof navEntries>[number]): MobileNavItem | undefined {
  if (e.builtin) {
    const to =
      e.builtin === 'notifications'
        ? '/notifications'
        : `${base}/todo${e.builtin === 'my_approvals' ? '?tab=initiated' : ''}`
    const item: MobileNavItem = { key: e.key, builtin: e.builtin, to }
    if (e.label) item.label = e.label
    return item
  }
  if (!e.to) return undefined
  if (e.key.startsWith('view:')) {
    const v = m.views?.[e.key.slice(5)]
    if (!v || desktopOnly(v)) return undefined
  }
  const item: MobileNavItem = { key: e.key, to: e.to }
  if (e.label) item.label = e.label
  return item
}

export interface SiteTab {
  kind: 'home' | 'nav' | 'todo' | 'me'
  to: string
  /** nav 项的显示名（内置标签由界面取文案）。 */
  label?: string
}

/**
 * 移动端应用站点的底部标签栏（第 12.6 节：navLayout 在移动端一律为底部标签栏）：
 * 首页、Navigation 的前两项（不含内置项）、待办、我的。
 */
export function siteTabs(app: string, m: UiManifest, base: string): SiteTab[] {
  const nav = mobileNav(app, m, base)
    .filter((i) => !i.builtin)
    .slice(0, 2)
    .map((i): SiteTab => ({ kind: 'nav', to: i.to, ...(i.label ? { label: i.label } : {}) }))
  return [{ kind: 'home', to: base }, ...nav, { kind: 'todo', to: `${base}/todo` }, { kind: 'me', to: `${base}/me` }]
}
