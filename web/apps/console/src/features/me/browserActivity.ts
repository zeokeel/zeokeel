// 浏览器插件：待确认请求、活动时间线与连接状态（platform.browser.*，第 20.6.5、16.8 节）。
// /me/browser 的纯逻辑：倒计时/过期/排序、动作与结果业务化、站点提取、顶部状态；以及能力调用参数。
import type { ApiClient } from '@zeokeel/api-client'
import type { StatusTone } from '@zeokeel/ui'

type Caller = Pick<ApiClient, 'call'>

const uuid = (): string => crypto.randomUUID()

// ---------- 能力输出类型（契约：platform.browser.confirmation.* / activity / session.stop） ----------

export type BrowserConfirmationKind = 'domain_grant' | 'network_request'

/** platform.browser.confirmation.list 的一项：仅本人、未决且未过期。 */
export interface BrowserConfirmation {
  id: string
  kind: BrowserConfirmationKind | (string & {})
  sessionId: string
  taskId?: string
  origin: string
  url: string
  method?: string
  resourceType?: string
  tabId?: number
  /** 待执行脚本全文（只读展示，不执行）。 */
  script: string
  scriptSha256: string
  /** 助理给出的业务说明（Agent 浏览器工具）。 */
  purpose?: string
  /** 请求在脚本结束后（保护期内）才发出（ADR-192）。 */
  afterScript?: boolean
  createdAt: string
  expiresAt: string
}

export interface BrowserConfirmationListOutput {
  items: BrowserConfirmation[]
}

export interface BrowserDecisionOutput {
  id: string
  status: 'allowed' | 'denied' | 'expired'
}

export interface BrowserActivityItem {
  at: string
  action: 'evaluate' | 'confirm' | 'grant' | (string & {})
  url: string
  result: unknown
  taskId?: string
  sessionId?: string
  origin?: string
  scriptSummary?: string
  scriptSha256?: string
  outcome?: 'ok' | 'denied' | 'error' | (string & {})
  durationMs?: number
  tabId?: number
}

export interface BrowserActivityOutput {
  items: BrowserActivityItem[]
  nextCursor?: string
}

export interface BrowserStopOutput {
  stopped: number
}

// ---------- 轮询与状态参数 ----------

/** 待确认请求轮询间隔（第 20.6.5 节：2s）。 */
export const BROWSER_POLL_MS = 2000
/** 活动时间线自动刷新间隔（实时面板）。 */
export const ACTIVITY_POLL_MS = 5000
/** 最近活动在该窗口内视为「助理正在操作浏览器」。 */
export const BROWSER_ACTIVE_WINDOW_MS = 5 * 60 * 1000

export const CONFIRMATIONS_QUERY_KEY = ['platform.browser.confirmation.list'] as const
export const ACTIVITY_QUERY_KEY = ['platform.browser.activity'] as const

// ---------- 待确认请求：倒计时、过期与排序 ----------

/** 距离到期的剩余秒数（向上取整；已过期或非法时间为 0）。 */
export function pendingRemainingSeconds(expiresAt: string, now: number): number {
  const t = Date.parse(expiresAt)
  if (!Number.isFinite(t)) return 0
  return Math.max(0, Math.ceil((t - now) / 1000))
}

/** 剩余秒数 → 分/秒（用于「剩余 1 分 15 秒」）。 */
export function remainingParts(seconds: number): { minutes: number; seconds: number } {
  const s = Math.max(0, Math.floor(seconds))
  return { minutes: Math.floor(s / 60), seconds: s % 60 }
}

/** 是否已过期：到期即过期；非法时间按已过期处理（fail-closed，不再展示可操作按钮）。 */
export function isPendingExpired(item: Pick<BrowserConfirmation, 'expiresAt'>, now: number): boolean {
  const t = Date.parse(item.expiresAt)
  return !Number.isFinite(t) || t <= now
}

/**
 * 展示用的待确认列表：过滤客户端已过期的请求，按到期时间升序（先到期先处理）；
 * 到期相同按创建时间升序，再按 id 稳定排序。已处理的请求由后端 list 移除或在本地标记后禁用。
 */
export function sortPending<T extends Pick<BrowserConfirmation, 'id' | 'createdAt' | 'expiresAt'>>(
  items: readonly T[],
  now: number,
): T[] {
  const expires = (p: T) => {
    const t = Date.parse(p.expiresAt)
    return Number.isFinite(t) ? t : 0
  }
  const created = (p: T) => {
    const t = Date.parse(p.createdAt)
    return Number.isFinite(t) ? t : 0
  }
  return items
    .filter((p) => !isPendingExpired(p, now))
    .sort((a, b) => expires(a) - expires(b) || created(a) - created(b) || a.id.localeCompare(b.id))
}

/** 待确认种类业务化：未知种类归 other，不直接展示原始枚举值。 */
export function pendingKind(kind: string | undefined): 'domain_grant' | 'network_request' | 'other' {
  return kind === 'domain_grant' || kind === 'network_request' ? kind : 'other'
}

// ---------- 活动时间线 ----------

/** 结构化页面动作在时间线中记为 page_<动作>（ADR-471）。 */
export const PAGE_ACTIONS = [
  'read',
  'screenshot',
  'wait',
  'click',
  'type',
  'select',
  'press',
  'scroll',
  'back',
  'close',
] as const
export type PageActionKey = `page_${(typeof PAGE_ACTIONS)[number]}`
export type ActivityActionKey =
  | 'evaluate'
  | 'confirm'
  | 'grant'
  | 'guard_request'
  | 'open_tab'
  | 'list_tabs'
  | 'user_stop'
  | PageActionKey
  | 'other'

const PAGE_ACTION_KEYS: ReadonlySet<string> = new Set(PAGE_ACTIONS.map((a) => `page_${a}`))
export type ActivityOutcomeKey = 'ok' | 'denied' | 'error' | 'unknown'

export function activityActionKey(action: string | undefined): ActivityActionKey {
  switch (action) {
    case 'evaluate':
    case 'confirm':
    case 'grant':
    case 'guard_request':
    case 'open_tab':
    case 'list_tabs':
    case 'user_stop':
      return action
  }
  return action !== undefined && PAGE_ACTION_KEYS.has(action) ? (action as PageActionKey) : 'other'
}

export function activityOutcomeKey(outcome: string | undefined): ActivityOutcomeKey {
  return outcome === 'ok' || outcome === 'denied' || outcome === 'error' ? outcome : 'unknown'
}

/** 结果色调：成功（绿）/ 已拒绝（橙，表示被拦截）/ 出错（红）/ 未知或旧记录（中性）。 */
export function activityOutcomeTone(outcome: string | undefined): StatusTone {
  switch (activityOutcomeKey(outcome)) {
    case 'ok':
      return 'success'
    case 'denied':
      return 'warning'
    case 'error':
      return 'error'
    default:
      return 'neutral'
  }
}

// ---------- 活动结果（result）的安全纯文本展示 ----------

/** 超过该长度或含换行的结果折叠展示（单行截断预览 + 可展开全文）；否则行内展示。 */
export const ACTIVITY_RESULT_INLINE_MAX = 160
const ACTIVITY_RESULT_PREVIEW_MAX = 80
const ACTIVITY_RESULT_MAX_DEPTH = 6

/**
 * 敏感键（对象字段）不展示：密码/token/secret/cookie/authorization/api key/credential/session 等。
 * 仅用于结果展示的保守脱敏；完整结果仍以平台审计为准。
 */
const SENSITIVE_KEY_RE =
  /^(password|passwd|pwd|token|access[-_]?token|refresh[-_]?token|id[-_]?token|secret|client[-_]?secret|cookie|set[-_]?cookie|authorization|api[-_]?key|credential|credentials|session[-_]?id|session)$/i

const JWT_RE = /^eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}$/
const BEARER_RE = /^bearer\s+\S+/i
const SECRET_ASSIGN_RE = /(?:password|passwd|pwd|token|secret|cookie|authorization|api[-_]?key)\s*[:=]\s*\S+/i

/** 字符串本身疑似凭据（JWT / Bearer / 密码或 token 赋值）：整段不展示。 */
export function looksSensitiveResultText(text: string): boolean {
  const t = text.trim()
  if (!t) return false
  return JWT_RE.test(t) || BEARER_RE.test(t) || SECRET_ASSIGN_RE.test(t)
}

const DROP = Symbol('drop')

function sanitizeResultValue(value: unknown, depth: number, seen: WeakSet<object>): unknown {
  if (value === null || value === undefined) return DROP
  if (typeof value === 'string') return looksSensitiveResultText(value) ? DROP : value
  if (typeof value === 'number') return Number.isFinite(value) ? value : DROP
  if (typeof value === 'boolean') return value
  if (typeof value !== 'object') return DROP
  if (seen.has(value)) return '[…]'
  if (depth >= ACTIVITY_RESULT_MAX_DEPTH) return '[…]'
  seen.add(value)
  try {
    if (Array.isArray(value)) {
      const arr = value.map((v) => sanitizeResultValue(v, depth + 1, seen)).filter((v) => v !== DROP)
      return arr.length === 0 ? DROP : arr
    }
    const out: Record<string, unknown> = {}
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      if (SENSITIVE_KEY_RE.test(k)) continue
      const sv = sanitizeResultValue(v, depth + 1, seen)
      if (sv !== DROP) out[k] = sv
    }
    return Object.keys(out).length === 0 ? DROP : out
  } finally {
    seen.delete(value)
  }
}

/**
 * 活动 result → 纯文本（供时间线安全展示；调用方必须以文本节点渲染，禁止按 HTML 解释）：
 * - 空（undefined/null/空串/空对象/空数组）→ 不展示（undefined）；
 * - 敏感内容（疑似凭据的字符串、敏感键字段）→ 整段隐藏或剔除敏感字段；剔除后为空则不展示；
 * - 字符串原样（去首尾空白）；数字/布尔转字符串；对象/数组 JSON 序列化（深度/循环保护）。
 */
export function activityResultText(result: unknown): string | undefined {
  if (result === undefined || result === null) return undefined
  if (typeof result === 'string') {
    const t = result.trim()
    if (!t || looksSensitiveResultText(t)) return undefined
    return t
  }
  if (typeof result === 'number') return Number.isFinite(result) ? String(result) : undefined
  if (typeof result === 'boolean') return String(result)
  const sanitized = sanitizeResultValue(result, 0, new WeakSet<object>())
  if (sanitized === DROP || sanitized === undefined || sanitized === null) return undefined
  if (typeof sanitized === 'string') {
    const t = sanitized.trim()
    return t && !looksSensitiveResultText(t) ? t : undefined
  }
  if (typeof sanitized === 'number') return Number.isFinite(sanitized) ? String(sanitized) : undefined
  if (typeof sanitized === 'boolean') return String(sanitized)
  try {
    const json = JSON.stringify(sanitized)
    if (!json || json === '{}' || json === '[]') return undefined
    return json
  } catch {
    return undefined
  }
}

/** 长结果（>160 字符或含换行）折叠展示；短结果行内展示。 */
export function activityResultFolded(text: string): boolean {
  return [...text].length > ACTIVITY_RESULT_INLINE_MAX || text.includes('\n')
}

/** 折叠时的单行预览：折叠空白并截断到 80 字符（末尾加 …）；完整文本放在 title/展开里。 */
export function activityResultPreview(text: string): string {
  const one = text.replace(/\s+/g, ' ').trim()
  const chars = [...one]
  return chars.length > ACTIVITY_RESULT_PREVIEW_MAX ? `${chars.slice(0, ACTIVITY_RESULT_PREVIEW_MAX).join('')}…` : one
}

/** 活动记录的站点：优先 origin；否则取 URL 主机；无法解析时回退原字符串（不抛异常）。 */
export function activitySite(item: Pick<BrowserActivityItem, 'origin' | 'url'>): string {
  if (item.origin) return item.origin
  try {
    const u = new URL(item.url)
    return u.host || u.protocol || item.url
  } catch {
    return item.url
  }
}

export type BrowserStatusKey = 'confirm' | 'active' | 'idle'

/**
 * 顶部常驻状态：有未决确认 → confirm（助理正在操作浏览器，等待你确认）；
 * 最近 5 分钟内有活动 → active；否则 idle。没有会话清单能力，用待确认 + 最近活动近似（说明见页面）。
 */
export function browserStatus(pendingCount: number, lastActivityAt: string | undefined, now: number): BrowserStatusKey {
  if (pendingCount > 0) return 'confirm'
  if (!lastActivityAt) return 'idle'
  const t = Date.parse(lastActivityAt)
  if (!Number.isFinite(t)) return 'idle'
  return now - t <= BROWSER_ACTIVE_WINDOW_MS ? 'active' : 'idle'
}

// ---------- 能力调用参数 ----------

/** 待确认列表查询（platform.browser.confirmation.list）。 */
export function confirmationsQuery(client: Caller) {
  return {
    queryKey: CONFIRMATIONS_QUERY_KEY,
    queryFn: async ({ signal }: { signal?: AbortSignal } = {}): Promise<BrowserConfirmationListOutput> =>
      client.call<BrowserConfirmationListOutput>('platform.browser.confirmation.list', {}, { signal }),
  }
}

/** 活动时间线一页：默认 20 条，按 nextCursor 分页。 */
export async function fetchBrowserActivity(
  client: Caller,
  opts: { limit?: number; cursor?: string; signal?: AbortSignal } = {},
): Promise<BrowserActivityOutput> {
  const args: Record<string, unknown> = { limit: opts.limit ?? 20 }
  if (opts.cursor) args.cursor = opts.cursor
  return client.call<BrowserActivityOutput>(
    'platform.browser.activity',
    args,
    opts.signal ? { signal: opts.signal } : {},
  )
}

/**
 * 对一条待确认请求做决定（每次调用生成新的幂等键：允许 → 拒绝的改判不应被幂等键复用；
 * 重复点击同一决定由后端幂等处理）。无需二次确认：这本身就是用户的决定。
 */
export async function decideConfirmation(
  client: Caller,
  id: string,
  allow: boolean,
  opts: { idempotencyKey?: string } = {},
): Promise<BrowserDecisionOutput> {
  return client.call<BrowserDecisionOutput>(
    'platform.browser.confirmation.decide',
    { id, allow },
    { ...opts, idempotencyKey: opts.idempotencyKey ?? uuid() },
  )
}

/** 断开本人全部浏览器连接（省略 sessionId）；停止后接入令牌、域级授权与在途请求立即失效。 */
export async function stopAllSessions(
  client: Caller,
  opts: { idempotencyKey?: string } = {},
): Promise<BrowserStopOutput> {
  return client.call<BrowserStopOutput>('platform.browser.session.stop', {}, opts)
}
