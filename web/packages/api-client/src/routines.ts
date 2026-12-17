// 个人助理定时任务（第 21.13 节，ADR-252～255）：
// - 员工：platform.agent.routine.list / get / preview / create / update / pause / resume / run_now / delete（AI 工作台 "定时任务"）；
// - 管理员：platform.agent.routine.admin_list / admin_pause（管理端 "AI 助理 → 定时任务"）。
// 时间规则是业务化的 schedule（每天 / 每个工作日 / 每周几 / 每月几号 / 每隔一段时间），服务端换算 cron 并给出中文描述。
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>
type MutOpts = { idempotencyKey?: string; signal?: AbortSignal }

export type RoutineScheduleKind = 'daily' | 'workdays' | 'weekly' | 'monthly' | 'interval'

export interface RoutineSchedule {
  kind: RoutineScheduleKind
  /** HH:MM（interval 不需要）。 */
  time?: string
  /** weekly：1 = 周一 … 7 = 周日。 */
  weekdays?: number[]
  /** monthly：每月几号。 */
  monthDay?: number
  /** interval：间隔分钟数。 */
  everyMinutes?: number
}

/** 触发方式（第 21.13.2 节）：schedule 按时间；record 记录新建或变化；date 日期快到时；todo 收到新待办。 */
export type RoutineTriggerKind = 'schedule' | 'record' | 'date' | 'todo'

export type RoutineRecordEvent = 'created' | 'updated' | 'transitioned'

/** 界面保存时一并提交的业务显示名（只用于描述）。 */
export interface RoutineTriggerLabels {
  app?: string
  object?: string
  field?: string
  fields?: string
  filter?: string
}

export interface RoutineTrigger {
  kind: RoutineTriggerKind
  app?: string
  object?: string
  events?: RoutineRecordEvent[]
  /** record：只在这些字段变化时（仅对 updated）。 */
  fields?: string[]
  /** 条件：第 7.2.1 节过滤语法。 */
  filter?: unknown
  /** date：日期字段与类型、提前天数。 */
  field?: string
  fieldType?: 'date' | 'datetime'
  daysBefore?: number
  /** todo：待办来源。 */
  source?: 'approval' | 'cc' | 'external'
  labels?: RoutineTriggerLabels
}

export type RoutineRunStatus = 'running' | 'waiting' | 'blocked' | 'done' | 'failed' | 'cancelled' | 'skipped'

export interface RoutineRun {
  id: string
  trigger?: 'schedule' | 'manual' | 'event'
  /** 事件触发的对象（记录标题 / 待办标题）。 */
  subjectTitle?: string
  status: RoutineRunStatus
  at: string
  scheduledAt?: string
  taskId?: string
  conversationId?: string
  summary?: string
  error?: string
  finishedAt?: string
}

export interface Routine {
  id: string
  user?: { id: string; displayName: string }
  name: string
  instruction: string
  schedule: RoutineSchedule
  /** 触发方式（旧后端省略 = 按时间）。 */
  trigger?: RoutineTrigger
  /** 同一条记录每天最多触发次数（事件触发）。 */
  perRecordDaily?: number
  /** 触发方式的中文描述，例如 "每个工作日 09:00"、"当「合同」新建时"。 */
  description: string
  timezone: string
  enabled: boolean
  adminPaused: boolean
  adminPauseReason?: string
  conversationId?: string
  nextRunAt: string | null
  lastRun?: RoutineRun
  createdAt: string
  updatedAt: string
  runs?: RoutineRun[]
}

export interface RoutineLimits {
  maxPerUser: number
  minIntervalMinutes: number
  used: number
}

export interface RoutineList {
  items: Routine[]
  limits: RoutineLimits
  timezone: string
}

export interface RoutinePreview {
  description: string
  cron?: string
  timezone?: string
  nextRuns: string[]
}

export interface RoutineInput {
  name: string
  instruction: string
  /** 按时间触发必填；日期触发只取每天检查时间；记录 / 待办触发不需要。 */
  schedule?: RoutineSchedule
  trigger?: RoutineTrigger
  perRecordDaily?: number
  timezone?: string
}

export interface RoutineRunNowResult {
  runId?: string
  taskId?: string
  conversationId?: string
  /** 日期触发：立即检查了一次，建了 fired 个任务。 */
  checked?: boolean
  fired?: number
}

export interface RoutineAdminSummary {
  total: number
  active: number
  paused: number
  adminPaused: number
  runs7d: number
  failed7d: number
}

export interface RoutineAdminList {
  items: Routine[]
  summary: RoutineAdminSummary
  nextCursor?: string
}

export type RoutineAdminStatus = 'active' | 'paused' | 'admin_paused'

/** 本人的定时任务、上限与默认时区。 */
export async function listRoutines(client: Caller, opts: { signal?: AbortSignal } = {}): Promise<RoutineList> {
  return client.call<RoutineList>('platform.agent.routine.list', {}, opts.signal ? { signal: opts.signal } : {})
}

/** 定时任务详情与最近 20 次运行记录。 */
export async function getRoutine(
  client: Caller,
  routineId: string,
  opts: { signal?: AbortSignal } = {},
): Promise<Routine> {
  return client.call<Routine>('platform.agent.routine.get', { routineId }, opts.signal ? { signal: opts.signal } : {})
}

/** 时间规则的中文描述与接下来 3 次运行时间（表单实时预览）。 */
export async function previewRoutine(
  client: Caller,
  schedule: RoutineSchedule,
  timezone?: string,
  opts: { signal?: AbortSignal } = {},
): Promise<RoutinePreview> {
  const args: Record<string, unknown> = { schedule }
  if (timezone) args.timezone = timezone
  return client.call<RoutinePreview>('platform.agent.routine.preview', args, opts.signal ? { signal: opts.signal } : {})
}

export async function createRoutine(client: Caller, input: RoutineInput, opts: MutOpts = {}): Promise<Routine> {
  const args: Record<string, unknown> = { name: input.name, instruction: input.instruction }
  if (input.schedule) args.schedule = input.schedule
  if (input.trigger) args.trigger = input.trigger
  if (input.perRecordDaily !== undefined) args.perRecordDaily = input.perRecordDaily
  if (input.timezone) args.timezone = input.timezone
  return client.call<Routine>('platform.agent.routine.create', args, opts)
}

export async function updateRoutine(
  client: Caller,
  routineId: string,
  patch: Partial<RoutineInput>,
  opts: MutOpts = {},
): Promise<Routine> {
  return client.call<Routine>('platform.agent.routine.update', { routineId, ...patch }, opts)
}

/** 暂停（enabled=false）或恢复（enabled=true）。管理员暂停的定时任务恢复时返回 conflict。 */
export async function setRoutineEnabled(
  client: Caller,
  routineId: string,
  enabled: boolean,
  opts: MutOpts = {},
): Promise<Routine> {
  return client.call<Routine>(
    enabled ? 'platform.agent.routine.resume' : 'platform.agent.routine.pause',
    { routineId },
    opts,
  )
}

/** 立即运行一次；上一次还没结束时 conflict。 */
export async function runRoutineNow(
  client: Caller,
  routineId: string,
  opts: MutOpts = {},
): Promise<RoutineRunNowResult> {
  return client.call<RoutineRunNowResult>('platform.agent.routine.run_now', { routineId }, opts)
}

export async function deleteRoutine(
  client: Caller,
  routineId: string,
  opts: MutOpts = {},
): Promise<{ id: string; deleted: boolean }> {
  return client.call<{ id: string; deleted: boolean }>('platform.agent.routine.delete', { routineId }, opts)
}

/** 管理员：全员定时任务概况。 */
export async function adminListRoutines(
  client: Caller,
  filter: { userId?: string; status?: RoutineAdminStatus; limit?: number; cursor?: string } = {},
  opts: { signal?: AbortSignal } = {},
): Promise<RoutineAdminList> {
  const args: Record<string, unknown> = {}
  if (filter.userId) args.userId = filter.userId
  if (filter.status) args.status = filter.status
  if (filter.limit) args.limit = filter.limit
  if (filter.cursor) args.cursor = filter.cursor
  return client.call<RoutineAdminList>(
    'platform.agent.routine.admin_list',
    args,
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 管理员：暂停 / 恢复某位员工的定时任务（写审计并通知员工）。 */
export async function adminPauseRoutine(
  client: Caller,
  routineId: string,
  paused: boolean,
  reason?: string,
  opts: MutOpts = {},
): Promise<Routine> {
  const args: Record<string, unknown> = { routineId, paused }
  if (reason) args.reason = reason
  return client.call<Routine>('platform.agent.routine.admin_pause', args, opts)
}
