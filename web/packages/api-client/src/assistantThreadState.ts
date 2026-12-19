// 对话条目与事件归约（任务事件 → 对话状态）以及按任务查询的派生视图。
// 个人助理对话归约（控制台工作台与移动端共用，ADR-208）：任务事件（platform.agent.task.events）→ 对话条目；
// 会话重建（platform.assistant.conversation.get + 事件快照）；SSE 断线以 since 重连。
// 本文件只产出业务数据与 i18n 键，不含界面文案（界面经各端 i18n 渲染）。
import { parseThreadForm, type ThreadForm } from './assistantThreadCards.ts'
import { parseThreadFile, type ThreadFileInfo } from './assistantThreadFile.ts'
import {
  parseThreadConnector,
  parseThreadMcp,
  parseThreadReauth,
  safeConnectUrl,
  type ThreadConnectorInfo,
  type ThreadMcpInfo,
  type ThreadReauthInfo,
} from './assistantThreadMcp.ts'
import { type AssistantQuestion, parseQuestions } from './assistantThreadQuestions.ts'
import {
  HIDDEN_STEP_TOOLS,
  PLAN_TOOL,
  parseCommandOutput,
  parseThreadPlan,
  type ThreadCommandOutput,
  type ThreadPlan,
} from './assistantThreadSteps.ts'
import { applyThinkingDelta, endThinking, finishStreaming, turnEntryId } from './assistantThreadStream.ts'
import {
  isTerminalTaskState,
  type PendingType,
  type SkipReasonKey,
  skipReasonKey,
  type TaskReasonKey,
  type ToolStatus,
  type ToolStatusInfo,
  type TurnFailReasonKey,
  taskReasonKey,
  taskStateKey,
  toolTitleText,
  turnFailReasonKey,
} from './assistantThreadTask.ts'
import { trackTaskTiming } from './assistantThreadTiming.ts'
import {
  parseBrowser,
  parseCard,
  parseMemory,
  type ThreadBrowserInfo,
  type ThreadCard,
  type ThreadMemoryInfo,
  type ToolTarget,
  toolTarget,
} from './assistantThreadTool.ts'
import { parseThreadCitations, parseThreadWeb, type ThreadWebInfo, type ThreadWebSource } from './assistantThreadWeb.ts'
import { isRecord, asNumber as num, asString as str } from './json.ts'
import type { AgentEventsResult, AgentTaskEvent, MessageAttachment } from './personalAssistant.ts'

// ---------- 对话条目与事件归约 ----------

export type ChatNoticeCode =
  | 'waiting_approval'
  | 'failed'
  | 'blocked'
  | 'cancelled'
  | 'turn_failed'
  | 'origin_changed'
  /** 按员工的 "总是允许" 规则自动执行了一次写操作（ADR-266）。 */
  | 'auto_rule'
export type WaitingForType = 'approval' | 'confirmation'

export interface ChatNotice {
  waitingForType?: WaitingForType
  /** 等待对象 ID（确认 ID / 审批实例 ID），用于内嵌确认卡与跳转。 */
  waitingId?: string
  waitingExpiresAt?: string
  /** 等待已结束（任务继续运行或进入终态）：内嵌确认卡收起。 */
  resolved?: boolean
  /** 等待中任务被停止或失败（没有继续）：卡片写 "已放弃" 而不是 "助理继续中"（B6，ADR-368）。 */
  abandoned?: boolean
  errorMessage?: string
  errorReasonKey?: TaskReasonKey
  turnReasonKey?: TurnFailReasonKey
  retryable?: boolean
  /** origin_changed：读到的外部内容来源（sandbox_output / browser_page / …），用于讲清原因。 */
  originReason?: string
  /** auto_rule：命中的规则（可撤销）与执行的操作。 */
  autoRule?: { ruleId: string; label: string; title?: string }
}

export interface ChatEntry {
  id: string
  /** plan：任务的计划清单（update_plan，ADR-328），每任务一条、原地刷新。 */
  kind: 'user' | 'assistant' | 'tool' | 'question' | 'notice' | 'result' | 'plan'
  taskId: string
  /** user / assistant / result 文本。 */
  text?: string
  /** assistant：增量仍在到达（逐字显示中）。 */
  streaming?: boolean
  /** assistant：员工停止了生成，回复停在这里（ADR-324）。 */
  stopped?: boolean
  /** assistant：回复引用的网页来源（模型自带搜索的 citations，ADR-481），显示在回复下方。 */
  citations?: ThreadWebSource[]
  /** assistant：本回合模型的思考过程（assistant_thinking_delta，ADR-325）与起止时间（事件时间）。 */
  thinking?: string
  thinkingStartedAt?: string
  thinkingEndedAt?: string
  /** assistant：思考过程超出外送上限，后续部分已省略。 */
  thinkingTruncated?: boolean
  /** user：本轮含粘贴的外部内容（按外部来源处理，写操作需确认）。 */
  pasted?: boolean
  /** user：本轮带了页面上下文（显示 "来自 …" 标记）。 */
  contextLabel?: string
  /** user：随消息发送的附件（ADR-431）。 */
  attachments?: MessageAttachment[]
  /** tool：调用 ID、业务标题、是否写操作与状态。 */
  callId?: string
  title?: string
  sideEffect?: boolean
  toolStatus?: ToolStatus
  pendingType?: PendingType
  skipReasonKey?: SkipReasonKey
  /** tool：应用里的去处（由能力 ID 推出）与运行时给出的卡片。 */
  target?: ToolTarget
  card?: ThreadCard
  /** tool：浏览器工具的详情或「去连接浏览器」提示（ADR-193）。 */
  browser?: ThreadBrowserInfo
  /** tool：记忆工具的结果（「已记住」与撤销，ADR-258）。 */
  memory?: ThreadMemoryInfo
  /** tool：联网工具（web_search / web_fetch）的来源与网页信息（ADR-271）。 */
  web?: ThreadWebInfo
  /** tool：文件工具（read_file / list_files / search_files / edit_file / write_file）的业务化摘要（ADR-314）。 */
  file?: ThreadFileInfo
  /** tool：我的 MCP 连接的工具（连接名、工具标题、失败原因，ADR-341）。 */
  mcp?: ThreadMcpInfo
  /** tool：外部服务尚未授权时 "去授权" 的站内地址（/me/connections?connect=…，ADR-236；自定义连接重新授权 /me/mcp-connections?reauthorize=…，ADR-380）。 */
  connectUrl?: string
  /** tool：连接授权过期、需要重新授权（ADR-380）。 */
  reauth?: ThreadReauthInfo
  /** tool：连接器调用（connector_run 等，ADR-401～404）：公司没开通 / 你关掉了等提示据此显示。 */
  connector?: ThreadConnectorInfo
  /** tool：能力 ID / 元工具名，只用于归类与业务化标题（界面不显示，ADR-327）。 */
  capabilityId?: string
  /** tool：开始 / 结束时间（事件 at），用于已用时与用时。 */
  startedAt?: string
  endedAt?: string
  /** tool：命令（bash）、查找关键词（search_capabilities）与命令输出摘要（ADR-329）。 */
  command?: string
  /** tool：模型对这条命令的一句话概括（bash 的 description，ADR-368），作为步骤标题。 */
  commandDescription?: string
  query?: string
  output?: ThreadCommandOutput
  /** plan：计划清单。 */
  plan?: ThreadPlan
  /** tool：是浏览器工具（对话中据此显示该任务的浏览器确认卡）。 */
  browserTool?: boolean
  /** question：问题正文/选项与回答状态。 */
  questions?: AssistantQuestion[]
  /** question：助理请你填写的表单（present_form，ADR-277）。 */
  form?: ThreadForm
  answered?: boolean
  answerSummary?: string
  /** notice：业务化提示（等待确认/审批、失败、阻塞、取消、本轮失败）。 */
  noticeCode?: ChatNoticeCode
  notice?: ChatNotice
}

export interface ConversationState {
  /** 最近一个任务（发送/归约的当前任务）。 */
  taskId?: string
  taskState?: string
  entries: ChatEntry[]
  /** 已收到（或结果事件给出）的最大事件 seq，断线重连时作为 since。 */
  lastSeq: number
  lastAssistantText?: string
  /** 任务到达终态（done/failed/cancelled）。 */
  terminal: boolean
  /** 流已以 result 结束或已收到终态事件。 */
  streamDone: boolean
  /** 每个任务的状态（多任务并行时用于决定订阅哪些任务、哪些任务的文件可以展示）。 */
  tasks?: Record<
    string,
    {
      state?: string
      lastSeq: number
      lastAssistantText?: string
      /** 任务开始 / 结束时间（回答操作栏的用时，ADR-331；由 assistantMessageActions 维护）。 */
      startedAt?: string
      endedAt?: string
    }
  >
}

export function initialConversationState(): ConversationState {
  return { entries: [], lastSeq: 0, terminal: false, streamDone: false, tasks: {} }
}

function taskInfo(state: ConversationState, taskId: string) {
  return state.tasks?.[taskId] ?? { lastSeq: 0 }
}

function withTask(
  state: ConversationState,
  taskId: string,
  patch: Partial<{ state: string; lastSeq: number; lastAssistantText: string }>,
): ConversationState {
  const prev = taskInfo(state, taskId)
  return { ...state, tasks: { ...(state.tasks ?? {}), [taskId]: { ...prev, ...patch } } }
}

/**
 * 开始一轮新任务：追加用户消息并重置流状态（保留同会话之前的对话条目）。
 * pasted=true 表示本轮含粘贴的外部内容；contextLabel 为本轮页面上下文的简述。
 */
export function appendUserMessage(
  state: ConversationState,
  taskId: string,
  text: string,
  pasted = false,
  contextLabel?: string,
  attachments?: readonly MessageAttachment[],
): ConversationState {
  const next: ConversationState = {
    ...state,
    taskId,
    taskState: 'queued',
    entries: [
      ...state.entries,
      {
        id: `user:${taskId}`,
        kind: 'user',
        taskId,
        text,
        ...(pasted ? { pasted: true } : {}),
        ...(contextLabel ? { contextLabel } : {}),
        ...(attachments && attachments.length > 0 ? { attachments: [...attachments] } : {}),
      },
    ],
    lastSeq: 0,
    lastAssistantText: undefined,
    terminal: false,
    streamDone: false,
  }
  return withTask(next, taskId, { state: 'queued', lastSeq: 0 })
}

function upsertTool(entries: ChatEntry[], patch: ChatEntry): ChatEntry[] {
  const i = entries.findIndex((e) => e.kind === 'tool' && e.taskId === patch.taskId && e.callId === patch.callId)
  if (i < 0) return [...entries, patch]
  const next = entries.slice()
  next[i] = { ...entries[i], ...patch }
  return next
}

/** 追加/更新提示：同任务同 code 的相邻提示替换，避免重试/重复状态变更堆叠。 */
function pushNotice(entries: ChatEntry[], entry: ChatEntry): ChatEntry[] {
  const last = entries[entries.length - 1]
  if (last?.kind === 'notice' && last.taskId === entry.taskId && last.noticeCode === entry.noticeCode) {
    const next = entries.slice()
    next[next.length - 1] = entry
    return next
  }
  return [...entries, entry]
}

/** 任务离开等待：该任务未结束的等待提示标记为已处理（内嵌确认卡收起）。 */
function resolveWaiting(entries: ChatEntry[], taskId: string, abandoned = false): ChatEntry[] {
  let changed = false
  const next = entries.map((e) => {
    if (e.kind === 'notice' && e.taskId === taskId && e.noticeCode === 'waiting_approval' && !e.notice?.resolved) {
      changed = true
      return { ...e, notice: { ...(e.notice ?? {}), resolved: true, ...(abandoned ? { abandoned: true } : {}) } }
    }
    return e
  })
  return changed ? next : entries
}

/** errorInfo：任务 payload.error → { errorMessage, errorReasonKey }（失败 / 阻塞原因的业务化展示；非对象返回 {}）。 */
export function errorInfo(raw: unknown): { errorMessage?: string; errorReasonKey?: TaskReasonKey } {
  if (!isRecord(raw)) return {}
  const msg = str(raw.message)?.trim()
  const rk = str(raw.reason)
  return {
    ...(msg ? { errorMessage: msg } : {}),
    ...(rk ? { errorReasonKey: taskReasonKey(rk) } : {}),
  }
}

/** done 状态变更里若带 result/summary 则优先使用。 */
export function summaryFromDonePayload(payload: Record<string, unknown>): string | undefined {
  const result = isRecord(payload.result) ? payload.result : undefined
  const fromResult = str(result?.summary)?.trim()
  if (fromResult) return fromResult
  const direct = str(payload.summary)?.trim()
  return direct || undefined
}

const turnOf = (payload: Record<string, unknown>): number | undefined => num(payload.turnSeq) ?? num(payload.seq)

/**
 * 把一条任务事件归约进对话状态：assistant 增量与整段文本、工具调用/结果业务摘要（含应用去处）、waiting_user 问题卡、
 * waiting_approval 等待卡（含确认 ID）、turn_failed/failed/blocked/cancelled 说明、done 结果（与最后一段回复相同时不重复）。
 */
export function applyAgentEvent(state: ConversationState, event: AgentTaskEvent): ConversationState {
  const { taskId, seq, type } = event
  const payload = event.payload ?? {}
  const prevTask = taskInfo(state, taskId)
  let base: ConversationState = {
    ...state,
    taskId,
    lastSeq: Math.max(state.lastSeq, seq),
  }
  base = withTask(base, taskId, { lastSeq: Math.max(prevTask.lastSeq, seq) })
  base = trackTaskTiming(base, event) // 用时（ADR-331）
  switch (type) {
    case 'auto_rule_applied': {
      // 按员工规则自动执行：每次一条，可撤销规则；同一事件重放不重复
      const ruleId = str(payload.ruleId)
      if (!ruleId) return base
      const id = `notice:${taskId}:auto_rule:${str(payload.callId) ?? seq}`
      if (base.entries.some((e) => e.id === id)) return base
      const title = str(payload.title)
      return {
        ...base,
        entries: [
          ...base.entries,
          {
            id,
            kind: 'notice',
            taskId,
            noticeCode: 'auto_rule',
            notice: { autoRule: { ruleId, label: str(payload.label) ?? '', ...(title ? { title } : {}) } },
          },
        ],
      }
    }
    case 'origin_changed': {
      // 读过外部内容后本任务的修改转为需要确认：同一任务只提示一次
      const id = `notice:${taskId}:origin_changed`
      if (base.entries.some((e) => e.id === id)) return base
      const reason = str(payload.reason)
      return {
        ...base,
        entries: [
          ...base.entries,
          {
            id,
            kind: 'notice',
            taskId,
            noticeCode: 'origin_changed',
            ...(reason ? { notice: { originReason: reason } } : {}),
          },
        ],
      }
    }
    case 'assistant_thinking_delta': {
      // 停止后迟到的思考不再显示（ADR-324）
      if (prevTask.state === 'cancelled') return base
      const entries = applyThinkingDelta(base.entries, taskId, event.at, payload)
      return entries ? { ...base, entries } : base
    }
    case 'assistant_delta': {
      const delta = str(payload.delta) ?? str(payload.text) ?? ''
      if (!delta) return base
      // 停止后迟到的增量不再显示（ADR-324）
      if (prevTask.state === 'cancelled') return base
      const turn = turnOf(payload)
      const id = `assistant:${taskId}:turn:${turn ?? 'x'}`
      const i = base.entries.findIndex((e) => e.id === id)
      if (i >= 0) {
        const entries = base.entries.slice()
        const prev = endThinking(entries[i] as ChatEntry, event.at)
        entries[i] = { ...prev, text: `${prev.text ?? ''}${delta}`, streaming: true }
        return { ...base, entries }
      }
      return { ...base, entries: [...base.entries, { id, kind: 'assistant', taskId, text: delta, streaming: true }] }
    }
    case 'assistant_message': {
      const text = str(payload.text)?.trim() ?? ''
      const turn = turnOf(payload)
      const deltaId = `assistant:${taskId}:turn:${turn ?? 'x'}`
      const di = base.entries.findIndex((e) => e.id === deltaId)
      if (!text) {
        if (di < 0) return base
        // 整段消息没有文本（只有工具调用）：结束增量显示
        const entries = base.entries.slice()
        entries[di] = { ...endThinking(entries[di] as ChatEntry, event.at), streaming: false }
        return { ...base, entries }
      }
      const withText = withTask({ ...base, lastAssistantText: text }, taskId, { lastAssistantText: text })
      const citations = parseThreadCitations(payload.citations)
      if (di >= 0) {
        const entries = withText.entries.slice()
        entries[di] = {
          ...endThinking(entries[di] as ChatEntry, event.at),
          text,
          streaming: false,
          ...(citations ? { citations } : {}),
        }
        return { ...withText, entries }
      }
      return {
        ...withText,
        entries: [
          ...withText.entries,
          { id: `assistant:${taskId}:${seq}`, kind: 'assistant', taskId, text, ...(citations ? { citations } : {}) },
        ],
      }
    }
    case 'tool_started': {
      const callId = str(payload.callId)
      if (!callId) return base
      const capabilityId = str(payload.capabilityId)
      // 计划与提交结果不作为步骤（ADR-327、328）
      if (capabilityId && HIDDEN_STEP_TOOLS.has(capabilityId)) return base
      const title = toolTitleText(str(payload.title))
      const target = toolTarget(capabilityId)
      const command = str(payload.command)
      const commandDescription = str(payload.description)?.trim()
      const query = str(payload.query)?.trim()
      const mcpStart = parseThreadMcp(payload.mcp)
      return {
        ...base,
        entries: upsertTool(base.entries, {
          id: `tool:${taskId}:${callId}`,
          kind: 'tool',
          taskId,
          callId,
          ...(title ? { title } : {}),
          ...(target ? { target } : {}),
          ...(str(payload.capabilityId)?.startsWith('browser_') ? { browserTool: true } : {}),
          ...(capabilityId ? { capabilityId } : {}),
          ...(event.at ? { startedAt: event.at } : {}),
          ...(command?.trim() ? { command } : {}),
          ...(commandDescription ? { commandDescription } : {}),
          ...(query ? { query } : {}),
          ...(mcpStart ? { mcp: mcpStart } : {}),
          sideEffect: payload.sideEffect === true,
          toolStatus: 'started',
        }),
      }
    }
    case 'tool_result': {
      const callId = str(payload.callId)
      if (!callId) return base
      const resultCap = str(payload.capabilityId)
      if (resultCap === PLAN_TOOL) {
        // 计划卡：每任务一条，出现在首次列计划的位置，之后原地刷新
        const plan = parseThreadPlan(payload.plan)
        if (!plan) return base
        const pid = `plan:${taskId}`
        const i = base.entries.findIndex((e) => e.id === pid)
        if (i >= 0) {
          const entries = base.entries.slice()
          entries[i] = { ...(entries[i] as ChatEntry), plan }
          return { ...base, entries }
        }
        return { ...base, entries: [...base.entries, { id: pid, kind: 'plan', taskId, plan }] }
      }
      if (resultCap && HIDDEN_STEP_TOOLS.has(resultCap)) return base
      const output = parseCommandOutput(payload.output)
      const questions = parseQuestions(payload.questions)
      const pending = str(payload.pending)
      let info: ToolStatusInfo = { status: payload.ok === true ? 'ok' : 'error' }
      if (pending === 'confirmation' || pending === 'approval' || pending === 'incomplete_effect') {
        info = { status: 'pending', pendingType: pending }
      } else if (payload.skipped === true) {
        info = { status: 'skipped', skipReasonKey: skipReasonKey(str(payload.reason)) }
      } else if (payload.ok === true && str(payload.status) === 'waiting_user') {
        info = { status: 'waiting_user', waitingUser: true }
      }
      const existing = base.entries.find((e) => e.kind === 'tool' && e.taskId === taskId && e.callId === callId)
      const card = parseCard(payload.card)
      const browser = parseBrowser(payload)
      const memory = parseMemory(payload.memory)
      const web = parseThreadWeb(payload.web)
      const file = parseThreadFile(payload.file)
      const mcpRes = parseThreadMcp(payload.mcp)
      const mcp = mcpRes || existing?.mcp ? { ...(existing?.mcp ?? {}), ...(mcpRes ?? {}) } : undefined
      // 我的连接：冷启动时开始事件的标题是"正在启动「xx」…"，以结果事件的工具标题为准（ADR-416）
      const mcpTitle = mcpRes ? str(payload.title)?.trim() : undefined
      // 只接受站内外部授权页地址（防止注入任意链接）
      const safeConnect = safeConnectUrl(payload.connectUrl)
      const reauth = parseThreadReauth(payload.reauth)
      const connector = parseThreadConnector(payload.connector)
      const recordId = str(payload.recordId)?.trim() || card?.recordId
      const capabilityId = str(payload.capabilityId)
      const target =
        toolTarget(capabilityId, recordId) ??
        (existing?.target && recordId ? { ...existing.target, recordId } : existing?.target)
      let entries = upsertTool(base.entries, {
        id: `tool:${taskId}:${callId}`,
        kind: 'tool',
        taskId,
        callId,
        ...(mcpTitle ? { title: mcpTitle } : existing?.title ? { title: existing.title } : {}),
        ...(target ? { target } : {}),
        ...(card ? { card } : {}),
        ...(browser ? { browser } : {}),
        ...(memory ? { memory } : {}),
        ...(web ? { web } : {}),
        ...(file ? { file } : {}),
        ...(mcp?.connection ? { mcp: mcp as ThreadMcpInfo } : {}),
        ...(safeConnect ? { connectUrl: safeConnect } : {}),
        ...(reauth ? { reauth } : {}),
        ...(connector ? { connector } : {}),
        ...(resultCap || existing?.capabilityId ? { capabilityId: existing?.capabilityId ?? resultCap } : {}),
        ...(event.at ? { endedAt: event.at } : {}),
        ...(output ? { output } : {}),
        sideEffect: existing?.sideEffect ?? payload.sideEffect === true,
        toolStatus: info.status,
        ...(info.pendingType ? { pendingType: info.pendingType } : {}),
        ...(info.skipReasonKey ? { skipReasonKey: info.skipReasonKey } : {}),
      })
      if (questions.length > 0) {
        const qid = `question:${taskId}:${callId}`
        const form = parseThreadForm(payload.form)
        if (!entries.some((e) => e.id === qid)) {
          entries = [...entries, { id: qid, kind: 'question', taskId, callId, questions, ...(form ? { form } : {}) }]
        }
      }
      return { ...base, entries }
    }
    case 'turn_failed': {
      const reasonKey = turnFailReasonKey(str(payload.reason))
      const retryable = payload.retryable === true
      // 本回合的回复不再增长：结束流式（保留已生成文字）
      const turnId = turnEntryId(taskId, turnOf(payload))
      return {
        ...base,
        entries: pushNotice(finishStreaming(base.entries, taskId, { turnId, at: event.at }), {
          id: `notice:${taskId}:${seq}:turn_failed`,
          kind: 'notice',
          taskId,
          noticeCode: 'turn_failed',
          notice: { turnReasonKey: reasonKey, retryable },
        }),
      }
    }
    case 'state_change': {
      const to = str(payload.to)
      const key = taskStateKey(to)
      let next: ConversationState = withTask({ ...base, taskState: to ?? base.taskState }, taskId, {
        ...(to ? { state: to } : {}),
      })
      if (key !== 'waiting_approval')
        next = { ...next, entries: resolveWaiting(next.entries, taskId, to === 'cancelled' || to === 'failed') }
      const error = errorInfo(payload.error)
      const wf = isRecord(payload.waitingFor) ? payload.waitingFor : undefined
      // 等待类型以后端下发为准（ADR-295）：confirmation = 本人确认（对话内直接处理），approval = 审批流（等他人审批）。
      // 升级前以 approval 记录的本人确认由迁移 0032 改写，这里不再按待处理步骤推断。
      const wfType =
        str(wf?.type) === 'confirmation' ? 'confirmation' : str(wf?.type) === 'approval' ? 'approval' : undefined
      const wfId = str(wf?.id)?.trim()
      const wfExpires = str(wf?.expiresAt)?.trim()
      switch (key) {
        case 'waiting_approval':
          return {
            ...next,
            entries: pushNotice(next.entries, {
              id: `notice:${taskId}:${seq}:waiting_approval`,
              kind: 'notice',
              taskId,
              noticeCode: 'waiting_approval',
              notice: {
                ...(wfType ? { waitingForType: wfType } : {}),
                ...(wfId ? { waitingId: wfId } : {}),
                ...(wfExpires ? { waitingExpiresAt: wfExpires } : {}),
              },
            }),
          }
        case 'failed':
          return {
            ...next,
            terminal: true,
            entries: pushNotice(finishStreaming(next.entries, taskId, { at: event.at }), {
              id: `notice:${taskId}:${seq}:failed`,
              kind: 'notice',
              taskId,
              noticeCode: 'failed',
              notice: { ...error },
            }),
          }
        case 'blocked':
          return {
            ...next,
            entries: pushNotice(next.entries, {
              id: `notice:${taskId}:${seq}:blocked`,
              kind: 'notice',
              taskId,
              noticeCode: 'blocked',
              notice: { ...error },
            }),
          }
        case 'cancelled':
          return {
            ...next,
            terminal: true,
            // 停止生成（ADR-324）：流式中的回复停在这里并标注 "已停止"
            entries: pushNotice(finishStreaming(next.entries, taskId, { stopped: true, at: event.at }), {
              id: `notice:${taskId}:${seq}:cancelled`,
              kind: 'notice',
              taskId,
              noticeCode: 'cancelled',
            }),
          }
        case 'done': {
          const summary = summaryFromDonePayload(payload)
          const lastEntry = [...next.entries].reverse().find((e) => e.kind === 'assistant' && e.taskId === taskId)
          const lastText = (taskInfo(base, taskId).lastAssistantText ?? lastEntry?.text ?? '').trim()
          let entries = next.entries.map((e) =>
            e.kind === 'assistant' && e.taskId === taskId && e.streaming ? { ...e, streaming: false } : e,
          )
          // 结果与最后一段回复相同时不重复显示；两者都没有时补一张通用完成卡（文本为空，由界面给兜底文案）。
          if (summary && summary !== lastText) {
            entries = [...entries, { id: `result:${taskId}:${seq}`, kind: 'result', taskId, text: summary }]
          } else if (
            !lastText &&
            !entries.some((e) => e.kind === 'tool' && e.taskId === taskId && e.browser?.connect)
          ) {
            // 已出「去连接浏览器」提示卡时，它就是本轮结论，不再补「已完成」兜底卡。
            entries = [...entries, { id: `result:${taskId}:${seq}`, kind: 'result', taskId, text: summary ?? '' }]
          }
          return { ...next, entries, terminal: true }
        }
        default:
          return next
      }
    }
    default:
      return base
  }
}

/** 以 SSE 终态结果收尾：若终态事件未到（或重连时只拿到 result），补一次终态归约并标记流已结束。 */
export function applyTaskResult(state: ConversationState, result: AgentEventsResult): ConversationState {
  const next: ConversationState = withTask(
    {
      ...state,
      taskId: result.taskId,
      lastSeq: Math.max(state.lastSeq, result.lastSeq),
      streamDone: true,
    },
    result.taskId,
    { lastSeq: Math.max(taskInfo(state, result.taskId).lastSeq, result.lastSeq) },
  )
  const known = taskInfo(state, result.taskId).state ?? (state.taskId === result.taskId ? state.taskState : undefined)
  if (known === result.state) {
    return isTerminalTaskState(result.state) ? { ...next, terminal: true } : next
  }
  const applied = applyAgentEvent(next, {
    taskId: result.taskId,
    seq: result.lastSeq,
    at: '',
    type: 'state_change',
    payload: { to: result.state },
  })
  return { ...applied, streamDone: true, terminal: isTerminalTaskState(result.state) ? true : applied.terminal }
}

/** 回答提交成功：把问题卡折叠为回答摘要。 */
export function markQuestionAnswered(state: ConversationState, entryId: string, summary: string): ConversationState {
  return {
    ...state,
    entries: state.entries.map((e) =>
      e.id === entryId && e.kind === 'question' ? { ...e, answered: true, answerSummary: summary } : e,
    ),
  }
}

/** 对话里仍在进行（非终态）的任务：页面据此订阅事件流（since = 该任务已收到的最大 seq）。 */
export function activeTasks(state: ConversationState): Array<{ taskId: string; since: number }> {
  const out: Array<{ taskId: string; since: number }> = []
  for (const [taskId, info] of Object.entries(state.tasks ?? {})) {
    if (!isTerminalTaskState(info.state)) out.push({ taskId, since: info.lastSeq })
  }
  return out
}

/** "需要你处理" 的条目：未回答的追问、未处理的等待确认/审批、阻塞（按出现顺序；同一任务只保留最新一条阻塞）。 */
export function attentionEntries(state: ConversationState): ChatEntry[] {
  const out: ChatEntry[] = []
  for (const e of state.entries) {
    const taskState = state.tasks?.[e.taskId]?.state
    if (e.kind === 'question' && !e.answered && taskState === 'waiting_user') out.push(e)
    else if (e.kind === 'notice' && e.noticeCode === 'waiting_approval' && !e.notice?.resolved) out.push(e)
    else if (e.kind === 'notice' && e.noticeCode === 'blocked' && taskState === 'blocked') {
      const i = out.findIndex((x) => x.kind === 'notice' && x.noticeCode === 'blocked' && x.taskId === e.taskId)
      if (i >= 0) out.splice(i, 1)
      out.push(e)
    }
  }
  return out
}

/** 对话中出现过的应用去处（去重，记录在前）："涉及的记录" 面板。 */
export function referencedTargets(state: ConversationState): ToolTarget[] {
  const seen = new Set<string>()
  const out: ToolTarget[] = []
  for (const e of state.entries) {
    if (e.kind !== 'tool') continue
    const t: ToolTarget | undefined =
      e.card && e.card.type !== 'file' && e.card.app && e.card.object
        ? { app: e.card.app, object: e.card.object, ...(e.card.recordId ? { recordId: e.card.recordId } : {}) }
        : e.target
    if (!t) continue
    const key = `${t.app}/${t.object}/${t.recordId ?? ''}`
    if (seen.has(key)) continue
    seen.add(key)
    out.push(t)
  }
  return out.sort((a, b) => Number(!!b.recordId) - Number(!!a.recordId))
}
