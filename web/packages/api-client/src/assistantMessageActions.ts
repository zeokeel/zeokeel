// 回答操作栏、编辑重发与回答评价（第 21.3.4.5 节，ADR-331～332）：
// - messageActionTargets：哪些条目挂操作栏（已结束任务的最后一段回复）、哪些员工消息可以编辑重发；
// - answerCopyText / taskTiming：复制的 Markdown 原文与用时；
// - truncateFromTask：编辑重发成功后在本地截掉该轮及之后各轮；
// - platform.assistant.feedback.set / list / stats。

import { type ConversationState, isTerminalTaskState } from './assistantThread.ts'
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>

export interface AnswerActionTarget {
  taskId: string
  /** 对话的最后一轮且已结束：可以 "重新生成"。 */
  canRegenerate: boolean
  /** 最后一轮被停止：可以 "继续"（从停下的地方接着做，ADR-367）。 */
  canContinue?: true
}

export interface MessageActionTargets {
  /** 条目 ID → 该条目下方挂回答操作栏。 */
  answers: Map<string, AnswerActionTarget>
  /** 可以编辑重发的员工消息条目 ID（该轮及之后各轮都已结束）。 */
  editable: Set<string>
}

/** 按任务出现顺序（员工消息的顺序）计算操作栏挂载点。 */
export function messageActionTargets(state: ConversationState): MessageActionTargets {
  const order: string[] = []
  const lastAnswer = new Map<string, string>()
  for (const e of state.entries) {
    if (e.kind === 'user' && !order.includes(e.taskId)) order.push(e.taskId)
    if ((e.kind === 'assistant' || e.kind === 'result') && !e.streaming) {
      // 空结果的兜底文字由界面补；它仍是一轮已结束的结果，也要有重新生成 / 评价入口。
      if (e.text?.trim() || e.kind === 'result') lastAnswer.set(e.taskId, e.id)
    }
  }
  // 停止时还没有回答文字：操作栏挂在 "已停止" 提示下（U5）
  for (const e of state.entries) {
    if (e.kind === 'notice' && e.noticeCode === 'cancelled' && !lastAnswer.has(e.taskId)) lastAnswer.set(e.taskId, e.id)
  }
  const terminal = (taskId: string) => isTerminalTaskState(state.tasks?.[taskId]?.state)
  const answers = new Map<string, AnswerActionTarget>()
  const lastTask = order.at(-1)
  for (const taskId of order) {
    const id = lastAnswer.get(taskId)
    if (!id || !terminal(taskId)) continue
    const isLast = taskId === lastTask
    const stopped = state.tasks?.[taskId]?.state === 'cancelled'
    answers.set(id, { taskId, canRegenerate: isLast, ...(isLast && stopped ? { canContinue: true as const } : {}) })
  }
  const editable = new Set<string>()
  // 从后往前：一旦遇到未结束的任务，它及之前的轮次都不能编辑（替换会波及进行中的任务）
  for (let i = order.length - 1; i >= 0; i--) {
    const taskId = order[i] as string
    if (!terminal(taskId)) break
    editable.add(`user:${taskId}`)
  }
  return { answers, editable: new Set([...editable].reverse()) }
}

/** 该任务全部回复的 Markdown 原文（多段以空行连接，结果与最后一段相同时不重复）。 */
export function answerCopyText(state: ConversationState, taskId: string): string {
  const parts: string[] = []
  for (const e of state.entries) {
    if (e.taskId !== taskId || (e.kind !== 'assistant' && e.kind !== 'result')) continue
    const t = e.text?.trim()
    if (t && parts.at(-1) !== t) parts.push(t)
  }
  return parts.join('\n\n')
}

export interface TaskTiming {
  startedAt?: string
  endedAt?: string
  /** 用时（毫秒）；开始或结束未知时省略。 */
  ms?: number
}

export function taskTiming(state: ConversationState, taskId: string): TaskTiming {
  const info = state.tasks?.[taskId]
  const out: TaskTiming = {}
  if (info?.startedAt) out.startedAt = info.startedAt
  if (info?.endedAt) out.endedAt = info.endedAt
  if (out.startedAt && out.endedAt) {
    const ms = Date.parse(out.endedAt) - Date.parse(out.startedAt)
    if (Number.isFinite(ms) && ms >= 0) out.ms = ms
  }
  return out
}

/** 编辑重发：去掉该轮（含）之后的所有条目与任务状态。 */
export function truncateFromTask(state: ConversationState, taskId: string): ConversationState {
  const order: string[] = []
  for (const e of state.entries) if (!order.includes(e.taskId)) order.push(e.taskId)
  const at = order.indexOf(taskId)
  if (at < 0) return state
  const drop = new Set(order.slice(at))
  const tasks = Object.fromEntries(Object.entries(state.tasks ?? {}).filter(([id]) => !drop.has(id)))
  const keep = order.slice(0, at)
  const last = keep.at(-1)
  const lastInfo = last ? tasks[last] : undefined
  return {
    ...state,
    entries: state.entries.filter((e) => !drop.has(e.taskId)),
    tasks,
    ...(last ? { taskId: last, taskState: lastInfo?.state } : { taskId: undefined, taskState: undefined }),
    terminal: true,
    streamDone: true,
  }
}

// ---------- 回答评价（ADR-331）----------

export type FeedbackRating = 'up' | 'down'
export type FeedbackReason = 'inaccurate' | 'incomplete' | 'verbose' | 'unsafe' | 'other'
export const FEEDBACK_REASONS: readonly FeedbackReason[] = ['inaccurate', 'incomplete', 'verbose', 'unsafe', 'other']
export const FEEDBACK_COMMENT_MAX = 500

export interface FeedbackItem {
  taskId: string
  rating: FeedbackRating
  reason?: FeedbackReason
  comment?: string
  updatedAt: string
}

export interface SetFeedbackInput {
  taskId: string
  rating: FeedbackRating | 'none'
  reason?: FeedbackReason | undefined
  comment?: string | undefined
}

export async function setAssistantFeedback(
  client: Caller,
  input: SetFeedbackInput,
  opts: { idempotencyKey?: string } = {},
): Promise<{ taskId: string; rating: string }> {
  const args: Record<string, unknown> = { taskId: input.taskId, rating: input.rating }
  if (input.rating === 'down') {
    if (input.reason) args.reason = input.reason
    const c = input.comment?.trim()
    if (c) args.comment = c
  }
  return client.call('platform.assistant.feedback.set', args, opts)
}

export async function listAssistantFeedback(
  client: Caller,
  conversationId: string,
  opts: { signal?: AbortSignal } = {},
): Promise<{ items: FeedbackItem[] }> {
  return client.call('platform.assistant.feedback.list', { conversationId }, opts.signal ? { signal: opts.signal } : {})
}

export function feedbackMap(
  items: readonly FeedbackItem[],
): Map<string, { rating: FeedbackRating; reason?: FeedbackReason }> {
  return new Map(items.map((i) => [i.taskId, { rating: i.rating, ...(i.reason ? { reason: i.reason } : {}) }]))
}

export interface FeedbackStats {
  days: number
  up: number
  down: number
  reasons: Array<{ reason: FeedbackReason | 'none' | (string & {}); count: number }>
  recent: Array<{
    taskId: string
    reason?: FeedbackReason | (string & {})
    comment: string
    updatedAt: string
    userName: string
    question: string
  }>
}

export async function getAssistantFeedbackStats(
  client: Caller,
  days = 30,
  opts: { signal?: AbortSignal } = {},
): Promise<FeedbackStats> {
  return client.call('platform.assistant.feedback.stats', { days }, opts.signal ? { signal: opts.signal } : {})
}

// ---------- 自动标题（ADR-333）----------

const TITLE_POLL_MS = 3000
const TITLE_POLL_WINDOW_MS = 30_000

/**
 * 会话列表的短轮询间隔：有会话仍在等待生成标题（titleSource = message）、最近任务已完成或被停止（被停止的对话也起标题，N5），
 * 且在 30 秒内有更新（会话或任务的更新时间取较晚者；长任务停止时会话的 updatedAt 早已超过 30 秒，fix8 X3）时每 3 秒再取，
 * 否则不轮询（react-query refetchInterval）。
 */
export function titlePollInterval(
  items: ReadonlyArray<{
    titleSource?: string
    updatedAt: string
    lastTask?: { state: string; updatedAt?: string } | null
  }>,
  now: number = Date.now(),
): number | false {
  const recent = (c: (typeof items)[number]) => {
    const at = Math.max(Date.parse(c.updatedAt) || 0, Date.parse(c.lastTask?.updatedAt ?? '') || 0)
    return now - at < TITLE_POLL_WINDOW_MS
  }
  const waiting = items.some(
    (c) =>
      c.titleSource === 'message' && (c.lastTask?.state === 'done' || c.lastTask?.state === 'cancelled') && recent(c),
  )
  return waiting ? TITLE_POLL_MS : false
}
