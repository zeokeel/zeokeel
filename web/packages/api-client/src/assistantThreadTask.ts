// 任务状态与原因、工具调用状态（assistantThread 的状态机词汇；只产出业务数据与 i18n 键）。
import type { AgentTaskEvent } from './personalAssistant.ts'

// ---------- 任务状态 / 原因 ----------

const KNOWN_TASK_STATES: readonly string[] = [
  'queued',
  'running',
  'waiting_user',
  'waiting_approval',
  'waiting_external',
  'blocked',
  'done',
  'failed',
  'cancelled',
]

export type TaskStateKey =
  | 'queued'
  | 'running'
  | 'waiting_user'
  | 'waiting_approval'
  | 'waiting_external'
  | 'blocked'
  | 'done'
  | 'failed'
  | 'cancelled'
  | 'other'

export function taskStateKey(state: string | undefined): TaskStateKey {
  return state && KNOWN_TASK_STATES.includes(state) ? (state as TaskStateKey) : 'other'
}

export function isTerminalTaskState(state: string | undefined): boolean {
  const k = taskStateKey(state)
  return k === 'done' || k === 'failed' || k === 'cancelled'
}

const WAITING_STATES: readonly string[] = ['waiting_user', 'waiting_approval', 'waiting_external']

/**
 * 这条事件是否让"等员工处理"的事项增减：任务进入或离开等待（确认、回答、审批、外部）。
 * 收到时让"待我处理"汇总与待办计数失效，侧栏角标立即更新（fix8 X2；停止后减少见 N7，ADR-374）。
 */
export function changesPendingWork(event: AgentTaskEvent): boolean {
  if (event.type !== 'state_change') return false
  const to = typeof event.payload.to === 'string' ? event.payload.to : ''
  const from = typeof event.payload.from === 'string' ? event.payload.from : ''
  return WAITING_STATES.includes(to) || WAITING_STATES.includes(from)
}

export type TaskReasonKey =
  | 'model_unavailable'
  | 'model_error'
  | 'budget_exhausted'
  | 'timeout'
  | 'incomplete_effect'
  | 'other'

export function taskReasonKey(reason: string | undefined): TaskReasonKey {
  return reason === 'model_unavailable' ||
    reason === 'model_error' ||
    reason === 'budget_exhausted' ||
    reason === 'timeout' ||
    reason === 'incomplete_effect'
    ? reason
    : 'other'
}

export type TurnFailReasonKey = 'interrupted' | 'model_error' | 'truncated' | 'refusal' | 'budget_exhausted' | 'other'

export function turnFailReasonKey(reason: string | undefined): TurnFailReasonKey {
  return reason === 'interrupted' ||
    reason === 'model_error' ||
    reason === 'truncated' ||
    reason === 'refusal' ||
    reason === 'budget_exhausted'
    ? reason
    : 'other'
}

export type SkipReasonKey = 'budget_exhausted' | 'max_tokens' | 'refusal' | 'other'

export function skipReasonKey(reason: string | undefined): SkipReasonKey {
  return reason === 'budget_exhausted' || reason === 'max_tokens' || reason === 'refusal' ? reason : 'other'
}

export const CAPABILITY_ID_RE = /^[a-z0-9_]+(\.[a-z0-9_]+)+$/

/** 工具调用/时间线展示的业务标题：能力 ID 形态的标题不外露（显示通用业务文案），空值返回 undefined。 */
export function toolTitleText(title: string | undefined): string | undefined {
  const t = title?.trim()
  if (!t || CAPABILITY_ID_RE.test(t)) return undefined
  return t
}

export type ToolStatus = 'started' | 'ok' | 'error' | 'pending' | 'skipped' | 'waiting_user'
export type PendingType = 'confirmation' | 'approval' | 'incomplete_effect'

export interface ToolStatusInfo {
  status: ToolStatus
  pendingType?: PendingType
  skipReasonKey?: SkipReasonKey
  waitingUser?: boolean
}

/** i18n 键（personalAssistant.toolStatus.*）：工具调用状态业务化文案。 */
export function toolStatusKey(info: ToolStatusInfo): string {
  if (info.status === 'started') return 'personalAssistant.toolStatus.started'
  if (info.status === 'ok') return 'personalAssistant.toolStatus.ok'
  if (info.status === 'error') return 'personalAssistant.toolStatus.error'
  if (info.status === 'waiting_user' || info.waitingUser) return 'personalAssistant.toolStatus.waitingUser'
  if (info.status === 'skipped') {
    switch (info.skipReasonKey) {
      case 'budget_exhausted':
        return 'personalAssistant.toolStatus.skippedBudget'
      case 'max_tokens':
        return 'personalAssistant.toolStatus.skippedTruncated'
      case 'refusal':
        return 'personalAssistant.toolStatus.skippedRefusal'
      default:
        return 'personalAssistant.toolStatus.skippedOther'
    }
  }
  switch (info.pendingType) {
    case 'approval':
      return 'personalAssistant.toolStatus.pendingApproval'
    case 'confirmation':
      return 'personalAssistant.toolStatus.pendingConfirmation'
    default:
      return 'personalAssistant.toolStatus.pendingIncomplete'
  }
}
