// "AI 模型" 页 "单个任务的上限（高级）"（第 20.3.7 节，ADR-307～310）：设置键与后端 agent_task_limits.go 一致，
// 经 platform.settings.get / update 读写；员工侧不可见。
import type { ApiClient } from '@zeokeel/api-client'

type Caller = Pick<ApiClient, 'call'>

export const TASK_LIMIT_KEYS = {
  maxCost: 'agent.task.max_cost',
  maxMinutes: 'agent.task.max_active_minutes',
  loopRepeat: 'agent.task.loop_repeat_limit',
  errorRepeat: 'agent.task.error_repeat_limit',
  contextWindow: 'assistant.context_window',
} as const

export type TaskLimitField = keyof typeof TASK_LIMIT_KEYS

export const TASK_LIMITS_QUERY_KEY = ['platform.settings.get', 'agent-task-limits'] as const

/** 默认值与取值范围（与后端 validateAgentTaskLimitSetting 一致）；maxCost 为 0 表示不限。 */
export const TASK_LIMIT_DEFAULTS: Record<TaskLimitField, number> = {
  maxCost: 0,
  maxMinutes: 120,
  loopRepeat: 20,
  errorRepeat: 5,
  contextWindow: 128000,
}

export const TASK_LIMIT_RANGES: Record<TaskLimitField, { min: number; max: number }> = {
  maxCost: { min: 0, max: 99_999_999 },
  maxMinutes: { min: 5, max: 1440 },
  loopRepeat: { min: 3, max: 200 },
  errorRepeat: { min: 2, max: 50 },
  contextWindow: { min: 8000, max: 2_000_000 },
}

export type TaskLimitsForm = Record<TaskLimitField, number>

/** 从 settings.get 的结果得到表单值（未设置或非法取默认）。 */
export function taskLimitsFrom(settings: Record<string, unknown> | undefined): TaskLimitsForm {
  const out = { ...TASK_LIMIT_DEFAULTS }
  for (const f of Object.keys(TASK_LIMIT_KEYS) as TaskLimitField[]) {
    const raw = settings?.[TASK_LIMIT_KEYS[f]]
    const n = typeof raw === 'number' ? raw : typeof raw === 'string' && raw.trim() !== '' ? Number(raw) : Number.NaN
    const r = TASK_LIMIT_RANGES[f]
    if (Number.isFinite(n) && n >= r.min && n <= r.max) out[f] = n
  }
  return out
}

/** 校验表单：返回出错的字段（整数字段必须是整数，都在范围内）。 */
export function taskLimitsErrors(form: TaskLimitsForm): TaskLimitField[] {
  const bad: TaskLimitField[] = []
  for (const f of Object.keys(TASK_LIMIT_KEYS) as TaskLimitField[]) {
    const v = form[f]
    const r = TASK_LIMIT_RANGES[f]
    if (!Number.isFinite(v) || v < r.min || v > r.max || (f !== 'maxCost' && !Number.isInteger(v))) bad.push(f)
  }
  return bad
}

export async function getTaskLimits(client: Caller, opts: { signal?: AbortSignal } = {}) {
  return client.call<{ settings: Record<string, unknown> }>(
    'platform.settings.get',
    { keys: Object.values(TASK_LIMIT_KEYS) },
    opts,
  )
}

/** 批量保存（settings.update values，走人工确认）。 */
export async function saveTaskLimits(client: Caller, form: TaskLimitsForm, opts: { idempotencyKey?: string } = {}) {
  const values: Record<string, number> = {}
  for (const f of Object.keys(TASK_LIMIT_KEYS) as TaskLimitField[]) values[TASK_LIMIT_KEYS[f]] = form[f]
  return client.call('platform.settings.update', { values }, opts)
}
