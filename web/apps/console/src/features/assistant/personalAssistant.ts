// /assistant 个人助理工作台纯逻辑：消息校验与粘贴标记、任务状态业务化、任务时间线与产出物、续跑错误归类。
// 对话事件归约（事件 → 对话条目、会话重建、断线重连）已下沉到 @zeokeel/api-client 的 assistantThread（ADR-208），
// 这里原样再导出，控制台各页面与测试继续从本文件引用。界面文案全部经 i18n，本文件只产出 key/业务数据。
import {
  type AgentTaskArtifact,
  type AgentTaskDetail,
  type AgentTaskEgress,
  type AgentTaskError,
  type AgentTaskEvent,
  type AgentTaskItem,
  type AgentTaskState,
  type AgentTaskTurn,
  ApiError,
  assistantThread,
  type ChatRef,
  errorInfo,
  type MessageAttachment,
} from '@zeokeel/api-client'
import type { StatusTone } from '@zeokeel/ui'

export const MAX_MESSAGE_LENGTH = 4000
export const TASK_LIST_LIMIT = 20

export const TASK_LIST_KEY = ['platform.agent.task.list'] as const
export const taskListKey = (limit: number = TASK_LIST_LIMIT) => ['platform.agent.task.list', limit] as const
export const taskDetailKey = (taskId: string) => ['platform.agent.task.get', taskId] as const
export const taskEventsKey = (taskId: string) => ['platform.agent.task.events', taskId] as const

// ---------- 对话归约（再导出 assistantThread）----------

export type TaskStateKey = assistantThread.TaskStateKey
export type TaskReasonKey = assistantThread.TaskReasonKey
export type TurnFailReasonKey = assistantThread.TurnFailReasonKey
export type SkipReasonKey = assistantThread.SkipReasonKey
export type ToolStatus = assistantThread.ToolStatus
export type PendingType = assistantThread.PendingType
export type ToolStatusInfo = assistantThread.ToolStatusInfo
export type ToolTarget = assistantThread.ToolTarget
export type AssistantQuestion = assistantThread.AssistantQuestion
export type AnswerValue = assistantThread.AnswerValue
export type AnswerDraft = assistantThread.AnswerDraft
export type AnswerMap = assistantThread.AnswerMap
export type ChatNoticeCode = assistantThread.ChatNoticeCode
export type WaitingForType = assistantThread.WaitingForType
export type ChatNotice = assistantThread.ChatNotice
export type ChatEntry = assistantThread.ChatEntry
export type ConversationState = assistantThread.ConversationState
export type FollowStatusName = assistantThread.FollowStatusName
export type FollowTaskEventsOptions = assistantThread.FollowTaskEventsOptions

export const {
  taskStateKey,
  isTerminalTaskState,
  taskReasonKey,
  turnFailReasonKey,
  skipReasonKey,
  toolTitleText,
  toolStatusKey,
  toolTarget,
  toolTargetHref,
  parseQuestions,
  buildAnswers,
  answerSummary,
  commandApprovalChoices,
  initialConversationState,
  appendUserMessage,
  summaryFromDonePayload,
  applyAgentEvent,
  applyTaskResult,
  markQuestionAnswered,
  activeTasks,
  attentionEntries,
  referencedTargets,
  hydrateConversation,
  followTaskEvents,
} = assistantThread

// ---------- 消息校验与粘贴标记 ----------

export type MessageError = 'required' | 'tooLong'

export type SendErrorKind = 'conflict' | 'unavailable' | 'other'

/** 发送失败归类：conflict（3 个活跃任务）/ unavailable（个人助理暂不可用）/ 其他（走 errorText 归类）。 */
export function classifySendError(error: unknown): SendErrorKind {
  if (error instanceof ApiError) {
    if (error.code === 'conflict') return 'conflict'
    if (error.code === 'unavailable') return 'unavailable'
  }
  return 'other'
}

/** 校验用户消息：去首尾空白后 1–4000 个字符（按字符数，与后端 rune 计数一致）。 */
export function validateMessage(text: string): { ok: true; message: string } | { ok: false; error: MessageError } {
  const message = text.trim()
  if (message === '') return { ok: false, error: 'required' }
  if ([...message].length > MAX_MESSAGE_LENGTH) return { ok: false, error: 'tooLong' }
  return { ok: true, message }
}

const PASTED_FROM_MAX = 2000
const PASTED_FROM_PREFIX = 'clipboard:'
const HTTP_URL_RE = /^https?:\/\/\S+$/i

/** 仅用于读取粘贴事件里的 clipboardData（不主动读取剪贴板权限、不阻塞）；缺失/异常时安全回退。 */
export interface ClipboardDataLike {
  getData?: (format: string) => string
}

function safeClipboardGet(data: ClipboardDataLike | null | undefined, format: string): string {
  try {
    return data?.getData?.(format) ?? ''
  } catch {
    return ''
  }
}

function pickHttpUrl(text: string): string | undefined {
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim()
    if (!line || line.startsWith('#')) continue
    if (HTTP_URL_RE.test(line)) return line
    // 多行/混合文本只取首行 URL 形态；否则忽略，避免把整段外部文本塞进 pastedFrom
    return undefined
  }
  return undefined
}

/**
 * 由粘贴事件的 clipboardData 生成 pastedFrom 标记（保守记为 clipboard；若剪贴板是单个 http(s) URL 则附来源 URL）。
 * 仅使用事件给的 clipboardData（不读剪贴板 API、不阻塞）；只接受 http/https，最长 2000 字符（与后端 maxLength 一致）。
 * 后端收到非空 pastedFrom 即按 console_paste → autonomous 判定（写操作需确认），防止外部粘贴内容被当作用户直接指令。
 */
export function pastedFromFor(data: ClipboardDataLike | null | undefined): string {
  const uriList = safeClipboardGet(data, 'text/uri-list')
  const plain = safeClipboardGet(data, 'text/plain')
  const url = pickHttpUrl(uriList) ?? pickHttpUrl(plain)
  if (!url) return 'clipboard'
  const maxUrl = PASTED_FROM_MAX - PASTED_FROM_PREFIX.length
  const trimmed = url.length > maxUrl ? url.slice(0, maxUrl) : url
  return `${PASTED_FROM_PREFIX}${trimmed}`
}

/** 输入变化时维护粘贴标记：清空输入（含仅剩空白）即清除；粘贴后继续编辑（非空）保留标记。 */
export function pastedFromAfterInput(previous: string | undefined, nextText: string): string | undefined {
  return nextText.trim() === '' ? undefined : previous
}

/** 发送参数：把本轮粘贴标记与页面上下文并入 platform.assistant.personal.chat 入参；纯键盘输入不带 pastedFrom。 */
export function composePersonalChatInput(input: {
  conversationId?: string | undefined
  message: string
  pastedFrom?: string | undefined
  context?: Record<string, unknown> | undefined
  refs?: readonly ChatRef[] | undefined
  attachments?: readonly MessageAttachment[] | undefined
}): {
  conversationId?: string
  message: string
  pastedFrom?: string
  context?: Record<string, unknown>
  refs?: readonly ChatRef[]
  attachments?: readonly MessageAttachment[]
} {
  const pastedFrom = input.pastedFrom?.trim()
  return {
    ...(input.conversationId ? { conversationId: input.conversationId } : {}),
    message: input.message,
    ...(pastedFrom ? { pastedFrom } : {}),
    ...(input.context && Object.keys(input.context).length > 0 ? { context: input.context } : {}),
    ...(input.refs && input.refs.length > 0 ? { refs: input.refs } : {}),
    ...(input.attachments && input.attachments.length > 0 ? { attachments: input.attachments } : {}),
  }
}

// ---------- 任务状态 / 来源业务化 ----------

export function taskStateTone(state: string | undefined): StatusTone {
  switch (taskStateKey(state)) {
    case 'done':
      return 'success'
    case 'failed':
    case 'blocked':
      return 'error'
    case 'waiting_user':
    case 'waiting_approval':
    case 'waiting_external':
      return 'warning'
    case 'running':
      return 'processing'
    default:
      return 'neutral'
  }
}

export type OriginKey = 'user_directive' | 'autonomous' | 'other'

export function originKey(origin: string | undefined): OriginKey {
  return origin === 'user_directive' || origin === 'autonomous' ? origin : 'other'
}

const isRecord = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === 'object' && !Array.isArray(v)
const str = (v: unknown): string | undefined => (typeof v === 'string' ? v : undefined)
const num = (v: unknown): number | undefined => (typeof v === 'number' && Number.isFinite(v) ? v : undefined)

export interface ResumeErrorInfo {
  kind: 'conflict' | 'other'
  /** conflict 时后端返回的业务 message（如“第 N 回合有副作用但结果未记录，不能确认继续…”），原样展示。 */
  backendMessage?: string
  error?: unknown
}

/**
 * 继续任务（platform.agent.task.resume）失败归类：conflict → 展示后端业务 message + “可取消后重新发起”提示；
 * 其他（not_found/forbidden/网络/平台缺陷）→ 交由 errorText 统一归类。
 */
export function resumeErrorInfo(error: unknown): ResumeErrorInfo {
  if (error instanceof ApiError && error.code === 'conflict') {
    const backendMessage = error.message?.trim()
    return { kind: 'conflict', ...(backendMessage ? { backendMessage } : {}) }
  }
  return { kind: 'other', error }
}

// ---------- 任务详情：时间线、产出物、耗时 ----------

export interface TimelineItem {
  id: string
  at: string
  tone: StatusTone
  /** i18n 键（personalAssistant.timeline.*）。 */
  labelKey: string
  params?: Record<string, string | number>
  /** 原始业务文本（后端业务错误消息、assistant 文本预览）。 */
  detail?: string
  detailKey?: string
}

const clip = (s: string, max: number): string => ([...s].length > max ? `${[...s].slice(0, max).join('')}…` : s)

/**
 * 任务详情时间线（业务动作，不是原始工具调用）：把事件流折叠为「开始处理 / 调用工具（业务标题+状态）/
 * 助理回复 / 等待回答/确认/审批 / 完成/失败/阻塞/取消 / Skill / 来源变更」等业务动作。
 */
export function buildTaskTimeline(events: readonly AgentTaskEvent[]): TimelineItem[] {
  const items: TimelineItem[] = []
  const toolIndex = new Map<string, number>()
  for (const ev of events) {
    const p = ev.payload ?? {}
    const at = ev.at
    switch (ev.type) {
      case 'turn_started': {
        items.push({ id: `turn:${ev.seq}`, at, tone: 'processing', labelKey: 'personalAssistant.timeline.turnStarted' })
        break
      }
      case 'assistant_message': {
        const text = str(p.text)?.trim()
        if (text) {
          items.push({
            id: `assistant:${ev.seq}`,
            at,
            tone: 'success',
            labelKey: 'personalAssistant.timeline.assistant',
            detail: clip(text, 120),
          })
        }
        break
      }
      case 'tool_started': {
        const callId = str(p.callId)
        const title = toolTitleText(str(p.title))
        const item: TimelineItem = {
          id: `tool:${ev.seq}`,
          at,
          tone: 'processing',
          labelKey: title ? 'personalAssistant.timeline.tool' : 'personalAssistant.timeline.toolGeneric',
          ...(title ? { params: { title } } : {}),
          detailKey: 'personalAssistant.toolStatus.started',
        }
        items.push(item)
        if (callId) toolIndex.set(callId, items.length - 1)
        break
      }
      case 'tool_result': {
        const callId = str(p.callId)
        const questions = parseQuestions(p.questions)
        const pending = str(p.pending)
        let info: ToolStatusInfo = { status: p.ok === true ? 'ok' : 'error' }
        if (pending === 'confirmation' || pending === 'approval' || pending === 'incomplete_effect') {
          info = { status: 'pending', pendingType: pending }
        } else if (p.skipped === true) {
          info = { status: 'skipped', skipReasonKey: skipReasonKey(str(p.reason)) }
        } else if (p.ok === true && str(p.status) === 'waiting_user') {
          info = { status: 'waiting_user', waitingUser: true }
        }
        const detailKey = toolStatusKey(info)
        const idx = callId !== undefined ? toolIndex.get(callId) : undefined
        // 浏览器动作（ADR-193）：时间线详情给出网站与页面（业务化，不显示脚本）。
        const browser = isRecord(p.browser) ? p.browser : undefined
        const browserDetail = browser
          ? [str(browser.site), str(browser.title)].filter((x): x is string => !!x && x.trim() !== '').join(' · ')
          : ''
        if (idx !== undefined && items[idx]) {
          const prev = items[idx]
          items[idx] = {
            ...prev,
            ...(browserDetail ? { detail: browserDetail } : {}),
            tone:
              info.status === 'error'
                ? 'error'
                : info.status === 'pending' || info.status === 'waiting_user'
                  ? 'warning'
                  : info.status === 'skipped'
                    ? 'neutral'
                    : 'success',
            detailKey,
          }
        } else if (questions.length > 0) {
          items.push({
            id: `tool-result:${ev.seq}`,
            at,
            tone: 'warning',
            labelKey: 'personalAssistant.timeline.askUser',
            detailKey,
          })
        }
        break
      }
      case 'turn_failed': {
        const retryable = p.retryable === true
        items.push({
          id: `turn-failed:${ev.seq}`,
          at,
          tone: retryable ? 'warning' : 'error',
          labelKey: retryable ? 'personalAssistant.timeline.turnRetry' : 'personalAssistant.timeline.turnFailed',
          detailKey: `personalAssistant.turnFail.${turnFailReasonKey(str(p.reason))}`,
        })
        break
      }
      case 'state_change': {
        const to = str(p.to)
        const key = taskStateKey(to)
        const error = errorInfo(p.error)
        const wf = isRecord(p.waitingFor) ? p.waitingFor : undefined
        const wfType =
          str(wf?.type) === 'approval' ? 'approval' : str(wf?.type) === 'confirmation' ? 'confirmation' : undefined
        items.push({
          id: `state:${ev.seq}`,
          at,
          tone: taskStateTone(to),
          labelKey: `personalAssistant.timeline.state.${key}`,
          ...(key === 'failed' || key === 'blocked'
            ? error.errorMessage
              ? { detail: error.errorMessage }
              : { detailKey: `personalAssistant.taskReason.${error.errorReasonKey ?? 'other'}` }
            : {}),
          ...(key === 'waiting_approval'
            ? {
                detailKey:
                  wfType === 'approval'
                    ? 'personalAssistant.timeline.awaitApproval'
                    : wfType === 'confirmation'
                      ? 'personalAssistant.timeline.awaitConfirmation'
                      : 'personalAssistant.timeline.awaitGeneric',
              }
            : {}),
        })
        break
      }
      case 'skill_loaded':
        items.push({
          id: `skill:${ev.seq}`,
          at,
          tone: 'processing',
          labelKey: 'personalAssistant.timeline.skillLoaded',
          params: { name: str(p.name) ?? '' },
        })
        break
      case 'skill_revoked': {
        const names = Array.isArray(p.names) ? p.names.map((n) => str(n) ?? '').filter(Boolean) : []
        items.push({
          id: `skill-revoked:${ev.seq}`,
          at,
          tone: 'warning',
          labelKey: 'personalAssistant.timeline.skillRevoked',
          params: { names: names.join('、') },
        })
        break
      }
      case 'auto_rule_applied':
        items.push({
          id: `auto-rule:${ev.seq}`,
          at,
          tone: 'processing',
          labelKey: 'autoRule.applied',
          params: { title: str(p.title) ?? str(p.label) ?? '' },
        })
        break
      case 'origin_changed':
        items.push({
          id: `origin:${ev.seq}`,
          at,
          tone: 'warning',
          labelKey: 'personalAssistant.timeline.originChanged',
        })
        break
      default:
        break
    }
  }
  return items
}

/** 没有事件快照（如事件读取失败）时用 turns 生成兜底时间线（业务动作：处理步骤 状态）。 */
export function buildTimelineFromTurns(turns: readonly AgentTaskTurn[]): TimelineItem[] {
  return turns.map((t) => ({
    id: `turn:${t.seq}`,
    at: t.startedAt,
    tone: t.state === 'failed' ? 'error' : t.state === 'done' ? 'success' : 'processing',
    labelKey:
      t.state === 'failed'
        ? 'personalAssistant.timeline.stepFailed'
        : t.state === 'done'
          ? 'personalAssistant.timeline.stepDone'
          : 'personalAssistant.timeline.stepRunning',
  }))
}

export interface ArtifactView {
  key: string
  kind: string
  name?: string
  bytes?: number
  sha256?: string
  workspacePath?: string
  appKey?: string
  fileId?: string
}

/** 解析 platform.agent.task.get 的 artifacts（未知形状安全跳过；不展示原始 JSON）。 */
export function parseArtifacts(raw: unknown): ArtifactView[] {
  if (!Array.isArray(raw)) return []
  const out: ArtifactView[] = []
  raw.forEach((item, index) => {
    if (!isRecord(item)) return
    const name = str(item.name)?.trim()
    const workspacePath = str(item.workspacePath)?.trim()
    const sha256 = str(item.sha256)?.trim()
    const bytes = num(item.bytes)
    out.push({
      key: `artifact:${index}:${name ?? workspacePath ?? ''}`,
      kind: str(item.kind)?.trim() || 'file',
      ...(name ? { name } : {}),
      ...(bytes !== undefined ? { bytes } : {}),
      ...(sha256 ? { sha256 } : {}),
      ...(workspacePath ? { workspacePath } : {}),
      ...(str(item.appKey) ? { appKey: str(item.appKey) } : {}),
      ...(str(item.fileId) ? { fileId: str(item.fileId) } : {}),
    })
  })
  return out
}

export function artifactDisplayName(a: Pick<ArtifactView, 'name' | 'workspacePath'>): string | undefined {
  if (a.name) return a.name
  if (a.workspacePath) return a.workspacePath.split('/').filter(Boolean).at(-1)
  return undefined
}

/** 耗时（updatedAt - createdAt）单位拆解：秒 / 分（1 位小数）/ 小时（1 位小数）；非法或负值按 0。 */
export function durationUnits(ms: number): { value: string; unit: 'seconds' | 'minutes' | 'hours' } {
  const safe = Number.isFinite(ms) && ms > 0 ? ms : 0
  const seconds = Math.round(safe / 1000)
  if (seconds < 60) return { value: String(seconds), unit: 'seconds' }
  const minutes = safe / 60_000
  if (minutes < 60) return { value: trimDecimal(minutes), unit: 'minutes' }
  return { value: trimDecimal(safe / 3_600_000), unit: 'hours' }
}

function trimDecimal(n: number): string {
  const rounded = Math.round(n * 10) / 10
  return Number.isInteger(rounded) ? String(rounded) : rounded.toFixed(1)
}

/** 任务耗时（createdAt → updatedAt；两者缺失/非法时为 0）。 */
export function taskDurationMs(task: Pick<AgentTaskItem, 'createdAt' | 'updatedAt'>): number {
  const a = Date.parse(task.createdAt)
  const b = Date.parse(task.updatedAt)
  if (!Number.isFinite(a) || !Number.isFinite(b)) return 0
  return Math.max(0, b - a)
}

export type {
  AgentTaskArtifact,
  AgentTaskDetail,
  AgentTaskEgress,
  AgentTaskError,
  AgentTaskItem,
  AgentTaskState,
  AgentTaskTurn,
}
