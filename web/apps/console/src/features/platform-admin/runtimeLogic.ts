// /admin/runtime 的纯逻辑与能力调用参数（platform.runtime.*，第 10.13、20.2、20.2.5、20.2.6 节）。
// 运行时（会话级隔离沙箱）仅平台管理员可见；runtime.enabled=false / 未接线 / doctor 不通过时全部 runtime.*
// 返回 unavailable（非可重试），页面据此在顶部常驻「当前环境不支持沙箱，已禁用」+ 原因，而不是显示平台缺陷。
import { type ApiClient, ApiError } from '@zeokeel/api-client'
import type { StatusTone } from '@zeokeel/ui'

type Caller = Pick<ApiClient, 'call'>

export type RuntimeState = 'absent' | 'creating' | 'running' | 'stopped' | 'resetting' | 'failed'

export interface RuntimeItem {
  id: string
  userId: string
  sessionId: string
  state: RuntimeState | (string & {})
  hostUid: number
  baseImage: string
  cpuMillis: number
  memoryMb: number
  diskMb: number
  pidsLimit: number
  lastActiveAt: string
  expiresAt: string
  createdAt: string
  /** 员工工作区已用 / 上限（MB，runtime.list 向后兼容新增）。 */
  usedMB?: number
  limitMB?: number
  /** 已停止 / 失败运行时的回收原因（runtime.list 向后兼容新增，U15）。 */
  endReason?: string
}

export interface RuntimeEventItem {
  at: string
  kind: string
  actor?: string | null
  detail?: unknown
}

export interface RuntimeDetail extends RuntimeItem {
  events: RuntimeEventItem[]
}

export interface RuntimeListOutput {
  items: RuntimeItem[]
  nextCursor?: string
}

export interface RuntimeEgressItem {
  taskId: string
  userId: string
  host: string
  port: number
  requestCount: number
  bytesOut: number
  bytesIn: number
  firstAt: string
  lastAt: string
}

export interface RuntimeEgressOutput {
  items: RuntimeEgressItem[]
  nextCursor?: string
}

export interface RuntimeGcResult {
  deleted: number
  freedBytes: number
}

export interface RuntimeStopOutput {
  runtimeId: string
  state: string
}

export interface RuntimeListFilter {
  userId?: string | undefined
  state?: string | undefined
}

/** 运行时列表每页条数（后端允许 1–200，默认 50）。 */
export const RUNTIME_LIMIT = 50
export const RUNTIME_LIST_KEY = ['platform.runtime.list'] as const
export const RUNTIME_EGRESS_KEY = ['platform.runtime.egress'] as const

/** 列表状态筛选的选项顺序（业务可读顺序）。 */
export const RUNTIME_FILTER_STATES: readonly RuntimeState[] = [
  'running',
  'creating',
  'resetting',
  'stopped',
  'failed',
  'absent',
]

export type RuntimeStateKey = 'absent' | 'creating' | 'running' | 'stopped' | 'resetting' | 'failed' | 'other'

/** 状态业务化：未知值归 other，不直接展示原始枚举值。 */
export function runtimeStateKey(state: string | undefined): RuntimeStateKey {
  return state === 'absent' ||
    state === 'creating' ||
    state === 'running' ||
    state === 'stopped' ||
    state === 'resetting' ||
    state === 'failed'
    ? state
    : 'other'
}

/** 状态色调：运行中（成功/健康）、创建/重置中（处理中）、已停止（中性）、失败（错误）。 */
export function runtimeStateTone(state: string | undefined): StatusTone {
  switch (runtimeStateKey(state)) {
    case 'running':
      return 'success'
    case 'creating':
    case 'resetting':
      return 'processing'
    case 'failed':
      return 'error'
    default:
      return 'neutral'
  }
}

function timestamp(v: string | null | undefined): number | undefined {
  if (!v) return undefined
  const t = Date.parse(v)
  return Number.isFinite(t) ? t : undefined
}

/** 运行中且已到到期时间（过期但仍显示运行中的异常/待回收项）。 */
export function isRuntimeExpired(item: Pick<RuntimeItem, 'state' | 'expiresAt'>, now: number): boolean {
  if (item.state !== 'running') return false
  const t = timestamp(item.expiresAt)
  return t !== undefined && t <= now
}

/** 是否显示到期时间：只有还在用的运行时（创建、运行、重置中）有意义；已停止的显示 "—"（U15）。 */
export function runtimeExpiresShown(item: Pick<RuntimeItem, 'state'>): boolean {
  return item.state !== 'stopped' && item.state !== 'failed'
}

/** 回收原因的业务文案（第 20.2.4 节；stopped = 手动停止）；未知原因归为 "其他"。 */
const END_REASONS: readonly string[] = [
  'ttl',
  'idle',
  'superseded',
  'conversation_deleted',
  'stale',
  'stopped',
  'killed',
  'failed',
]

/** 列表 "回收原因" 列的文案键；运行中或没有原因时 undefined（U15）。 */
export function runtimeEndReasonKey(item: Pick<RuntimeItem, 'state' | 'endReason'>): string | undefined {
  if (runtimeExpiresShown(item) || !item.endReason) return undefined
  return `runtime.eventReason.${END_REASONS.includes(item.endReason) ? item.endReason : 'other'}`
}

export interface RuntimeSummary {
  total: number
  running: number
  stopped: number
  failed: number
  other: number
  expired: number
}

/** 概览：对已加载的运行时列表按状态计数（无后端聚合能力；加载更多后继续累计）。 */
export function runtimeSummary(items: readonly RuntimeItem[], now: number): RuntimeSummary {
  const out: RuntimeSummary = { total: items.length, running: 0, stopped: 0, failed: 0, other: 0, expired: 0 }
  for (const it of items) {
    switch (runtimeStateKey(it.state)) {
      case 'running':
        out.running++
        break
      case 'stopped':
        out.stopped++
        break
      case 'failed':
        out.failed++
        break
      default:
        out.other++
        break
    }
    if (isRuntimeExpired(it, now)) out.expired++
  }
  return out
}

export type RuntimeRowAction = 'detail' | 'stop' | 'reset'

/** 行操作：详情恒有；运行中（含创建/重置中）可停止+重置；已停止/失败只能重置；不存在只有详情。 */
export function runtimeRowActions(state: string | undefined): RuntimeRowAction[] {
  const key = runtimeStateKey(state)
  if (key === 'running' || key === 'creating' || key === 'resetting') return ['detail', 'stop', 'reset']
  if (key === 'stopped' || key === 'failed') return ['detail', 'reset']
  return ['detail']
}

/** 毫核 → 核（去掉多余的 0）：1000 → 1、1500 → 1.5、250 → 0.25。 */
export function formatCpu(cpuMillis: number): string {
  if (!Number.isFinite(cpuMillis) || cpuMillis < 0) return '0'
  const cores = cpuMillis / 1000
  return Number.isInteger(cores) ? String(cores) : String(Math.round(cores * 1000) / 1000)
}

/** 内存 / 磁盘容量：≥ 1024 MB 用 GB 简写（最多一位小数），让运行时列表的占用列保持单行。 */
export function formatCapacityMb(mb: number): string {
  if (!Number.isFinite(mb) || mb < 0) return '0 MB'
  if (mb < 1024) return `${mb} MB`
  return `${Math.round((mb / 1024) * 10) / 10} GB`
}

export { formatBytes } from '../../shared/bytes.ts'

export type RuntimeEventKindKey = 'create' | 'start' | 'stop' | 'reset' | 'kill' | 'fail' | 'expire' | 'other'

export function runtimeEventKindKey(kind: string | undefined): RuntimeEventKindKey {
  return kind === 'create' ||
    kind === 'start' ||
    kind === 'stop' ||
    kind === 'reset' ||
    kind === 'kill' ||
    kind === 'fail' ||
    kind === 'expire'
    ? kind
    : 'other'
}

/** 事件色调：创建/重置中、启动成功、停止中性、强杀警告、失败错误、过期中性。 */
export function runtimeEventKindTone(kind: string | undefined): StatusTone {
  switch (runtimeEventKindKey(kind)) {
    case 'start':
      return 'success'
    case 'create':
    case 'reset':
      return 'processing'
    case 'kill':
      return 'warning'
    case 'fail':
      return 'error'
    default:
      return 'neutral'
  }
}

export interface EventDetailPair {
  key: string
  value: string
}

/**
 * 事件 detail（任意 JSON）→ 可读键值对：跳过内部 baseImage 哈希与空值；对象/数组安全字符串化。
 * 页面按键名做业务化翻译（未知键回退原键名），值里的状态枚举再由页面业务化。
 */
export function runtimeEventDetailPairs(detail: unknown): EventDetailPair[] {
  if (!detail || typeof detail !== 'object' || Array.isArray(detail)) return []
  const out: EventDetailPair[] = []
  for (const [key, raw] of Object.entries(detail as Record<string, unknown>)) {
    if (key === 'baseImage') continue
    if (raw === null || raw === undefined || raw === '') continue
    let value: string
    if (Array.isArray(raw))
      value = raw.map((x) => (typeof x === 'object' && x !== null ? JSON.stringify(x) : String(x))).join(', ')
    else if (typeof raw === 'object') value = JSON.stringify(raw)
    else value = String(raw)
    if (value === '') continue
    out.push({ key, value })
  }
  return out
}

export interface RuntimeUnavailableInfo {
  reason: string
  hint: string
}

/**
 * runtime.* 返回 unavailable 时的降级信息（第 20.2.5 节：显式禁用，不静默失败）。
 * 该 unavailable 的 retryable 通常为 false，ADR-041 会把它当平台缺陷隐藏消息，所以这里直接取原始消息/hint。
 */
export function runtimeUnavailableInfo(error: unknown): RuntimeUnavailableInfo | undefined {
  if (!(error instanceof ApiError) || error.code !== 'unavailable') return undefined
  return { reason: error.message, hint: error.hint ?? '' }
}

// ---------- 能力调用参数 ----------

export function runtimeDetailKey(runtimeId: string): readonly [string, string] {
  return ['platform.runtime.get', runtimeId]
}

export function runtimeListKey(filter: RuntimeListFilter): readonly [string, string, string] {
  return [RUNTIME_LIST_KEY[0], filter.userId ?? '', filter.state ?? '']
}

export function runtimeListArgs(filter: RuntimeListFilter, cursor?: string): Record<string, unknown> {
  return {
    limit: RUNTIME_LIMIT,
    ...(filter.userId ? { userId: filter.userId } : {}),
    ...(filter.state ? { state: filter.state } : {}),
    ...(cursor ? { cursor } : {}),
  }
}

export async function fetchRuntimeList(
  client: Caller,
  filter: RuntimeListFilter,
  opts: { cursor?: string; signal?: AbortSignal } = {},
): Promise<RuntimeListOutput> {
  return client.call<RuntimeListOutput>(
    'platform.runtime.list',
    runtimeListArgs(filter, opts.cursor),
    opts.signal ? { signal: opts.signal } : {},
  )
}

export async function fetchRuntimeDetail(
  client: Caller,
  runtimeId: string,
  opts: { signal?: AbortSignal } = {},
): Promise<RuntimeDetail> {
  return client.call<RuntimeDetail>('platform.runtime.get', { runtimeId }, opts.signal ? { signal: opts.signal } : {})
}

/** 出网流量一页（只读聚合；按 lastAt 降序 cursor 分页）。 */
export async function fetchRuntimeEgress(
  client: Caller,
  opts: { limit?: number; cursor?: string; signal?: AbortSignal } = {},
): Promise<RuntimeEgressOutput> {
  const args: Record<string, unknown> = { limit: opts.limit ?? RUNTIME_LIMIT }
  if (opts.cursor) args.cursor = opts.cursor
  return client.call<RuntimeEgressOutput>('platform.runtime.egress', args, opts.signal ? { signal: opts.signal } : {})
}

/** 停止运行时（Confirm=human；428 由 api-client 的全局确认对话框处理）。 */
export async function stopRuntime(
  client: Caller,
  runtimeId: string,
  opts: { idempotencyKey?: string } = {},
): Promise<RuntimeStopOutput> {
  return client.call<RuntimeStopOutput>('platform.runtime.stop', { runtimeId }, opts)
}

/** 重置运行时（销毁并重建，保留 workspace；Confirm=human）。 */
export async function resetRuntime(
  client: Caller,
  runtimeId: string,
  opts: { idempotencyKey?: string } = {},
): Promise<RuntimeStopOutput> {
  return client.call<RuntimeStopOutput>('platform.runtime.reset', { runtimeId }, opts)
}

/** 回收（dryRun=true 只统计不删除；实际回收 Confirm=human 且 destructive）。 */
export async function runRuntimeGC(
  client: Caller,
  dryRun: boolean,
  opts: { idempotencyKey?: string } = {},
): Promise<RuntimeGcResult> {
  return client.call<RuntimeGcResult>('platform.runtime.gc', { dryRun }, opts)
}
