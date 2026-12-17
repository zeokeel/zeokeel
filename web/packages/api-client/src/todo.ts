// 统一待办、通知中心与全局搜索（规格第 10.13 节、第 13.2.4 节；ADR-092、093、094）。
// 后端 internal/platform/todos.go、notifyprefs.go、notifications.go 与 internal/search/global.go。

import type { NotificationKind, NotificationLink } from './platform.ts'

// ---------- 统一待办（platform.todo.*） ----------

export type TodoSource = 'approval' | 'cc' | 'external'
export type TodoStatus = 'open' | 'done' | 'canceled'

/** 待办链接：同通知链接，测试环境另带 env。 */
export type TodoLink = NotificationLink & { env?: 'prod' | 'test' }

export interface TodoItem {
  id: string
  source: TodoSource
  /** 审批与抄送：应用 key；外部待办为 null。 */
  app: string | null
  appName: string | null
  env: 'prod' | 'test'
  /** 外部待办的来源系统标识（如 erp）。 */
  system: string | null
  /** 审批任务 ID 或外部 ID。 */
  refId: string
  title: string
  summary: string | null
  link: TodoLink | null
  url: string | null
  status: TodoStatus
  dueAt: string | null
  /** 委托：原审批人。 */
  delegatedFrom: string | null
  createdAt: string
  updatedAt: string
  doneAt: string | null
}

export interface TodoListInput {
  /** 默认 open（待处理）；done 已处理；all 全部。 */
  status?: 'open' | 'done' | 'all'
  source?: TodoSource
  /** 应用 key 或外部系统标识。 */
  app?: string
  limit?: number
  cursor?: string
}

export interface TodoListOutput {
  items: TodoItem[]
  nextCursor?: string
}

export interface TodoCountOutput {
  open: number
  bySource: Partial<Record<TodoSource, number>>
  /** 应用 key → 待办数；外部待办的键为空字符串。 */
  byApp: Record<string, number>
}

export interface TodoPushItem {
  externalId: string
  /** 用户 ID 或用户名。 */
  user: string
  title: string
  summary?: string
  url: string
  dueAt?: string
  status: TodoStatus
}

export interface TodoPushInput {
  system: string
  items: TodoPushItem[]
}

export interface TodoPushOutput {
  accepted: number
  skipped: Array<{ externalId: string; user: string; reason: string }>
}

/** 待办的打开方式：审批与抄送按链接进入站点审批页；外部待办在新窗口打开 http(s) 地址。 */
export type TodoTarget =
  | { kind: 'link'; link: TodoLink; env: 'prod' | 'test' }
  | { kind: 'external'; url: string }
  | null

const HTTP = /^https?:\/\//i

export function todoTarget(t: Pick<TodoItem, 'source' | 'link' | 'url' | 'env'>): TodoTarget {
  if (t.source === 'external') return t.url && HTTP.test(t.url) ? { kind: 'external', url: t.url } : null
  if (!t.link) return null
  return { kind: 'link', link: t.link, env: t.link.env === 'test' || t.env === 'test' ? 'test' : 'prod' }
}

export type DueState = 'overdue' | 'soon' | 'later' | 'none'

/** 到期提示：已过期、24 小时内到期、较远或没有期限。 */
export function dueState(dueAt: string | null | undefined, now: number = Date.now()): DueState {
  if (!dueAt) return 'none'
  const d = Date.parse(dueAt)
  if (Number.isNaN(d)) return 'none'
  if (d <= now) return 'overdue'
  return d - now <= 24 * 3_600_000 ? 'soon' : 'later'
}

// ---------- 通知中心（platform.notification.count / mark_all_read / preferences.*） ----------

export interface NotificationCountOutput {
  unread: number
  byKind: Partial<Record<NotificationKind, number>>
}

export interface NotificationMarkAllReadInput {
  kind?: NotificationKind
  app?: string
}

export type NotificationChannel = 'email' | 'im'

export interface NotificationPreference {
  kind: NotificationKind
  /** 站内通知之外的渠道；空数组表示只收站内通知。 */
  channels: NotificationChannel[]
  /** 本人设置过（否则为默认值）。 */
  custom?: boolean
}

export interface NotificationPreferencesOutput {
  items: NotificationPreference[]
}

export interface NotificationPreferencesSetInput {
  items: Array<{ kind: NotificationKind; channels: NotificationChannel[] }>
}

// ---------- 全局搜索（platform.search） ----------

export interface GlobalSearchInput {
  query: string
  apps?: string[]
  limit?: number
}

export interface GlobalSearchHit {
  app: string
  appTitle?: string
  object: string
  objectTitle?: string
  id: string
  title: string
  /** 命中片段，命中词用【】标记（纯文本）。 */
  snippet: string
  score: number
}

export interface GlobalSearchSkipped {
  app: string
  reason: 'timeout' | 'error'
}

export interface GlobalSearchOutput {
  results: GlobalSearchHit[]
  partial: boolean
  skipped: GlobalSearchSkipped[]
}

export interface SnippetPart {
  text: string
  hit: boolean
}

/** 把【】标记的命中片段拆成普通文本与命中词（按纯文本渲染，不解析 HTML）。括号不成对时按原文。 */
export function snippetParts(s: string): SnippetPart[] {
  const out: SnippetPart[] = []
  let rest = s
  while (rest) {
    const open = rest.indexOf('【')
    const close = open < 0 ? -1 : rest.indexOf('】', open + 1)
    if (open < 0 || close < 0) {
      out.push({ text: rest, hit: false })
      break
    }
    if (open > 0) out.push({ text: rest.slice(0, open), hit: false })
    if (close > open + 1) out.push({ text: rest.slice(open + 1, close), hit: true })
    rest = rest.slice(close + 1)
  }
  return out
}

export interface SearchHitGroup {
  app: string
  title: string
  hits: GlobalSearchHit[]
}

/** 按应用分组：组按首次出现的顺序（结果已按分数降序，即组内最高分），组内保持原顺序。 */
export function groupSearchHits(hits: readonly GlobalSearchHit[]): SearchHitGroup[] {
  const m = new Map<string, SearchHitGroup>()
  for (const h of hits) {
    let g = m.get(h.app)
    if (!g) {
      g = { app: h.app, title: h.appTitle || h.app, hits: [] }
      m.set(h.app, g)
    }
    g.hits.push(h)
  }
  return [...m.values()]
}
