// 个人助理工作台（/assistant，第 20.6.1–20.6.4、14.11 节）：
// - platform.assistant.personal.chat：发送一条消息（{conversationId?, message, scope?, context?, pastedFrom?} → {conversationId, taskId, stream:true}）；
// - platform.agent.task.list / get / answer / cancel：任务列表、任务详情、回答追问、取消任务；
// - platform.agent.task.events：SSE 事件流（Accept: text/event-stream + {taskId, since?, follow?}）：
//   event: task_event → {taskId, seq, at, type, payload}；终态以 event: result → {taskId, state, lastSeq} 结束；
//   流开始前的错误（任务不存在/非本人/参数错误）按普通 JSON 错误返回；流开始后以 event: error 返回。
// 断线后由调用方以最后收到的 seq 作为 since 重连补齐（第 20.6.4 节）。
import { type ChatRef, chatRefsForWire } from './chatRefs.ts'
import type { ApiClient } from './client.ts'
import { errorFromResponse } from './errors.ts'
import { isRecord, asNumber as num, asString as str } from './json.ts'
import { decodeSseBody, parseJsonText, parseSse, streamCall } from './sse.ts'
import { defaultTransport, type Transport } from './transport.ts'
import { trimTrailingSlashes } from './url.ts'

type Caller = Pick<ApiClient, 'call'>

export interface PersonalChatInput {
  conversationId?: string
  message: string
  /** 本轮允许的能力子集；省略或空数组表示服务端计算的全量可调能力。 */
  scope?: { caps?: string[] }
  /** 页面注入的当前上下文（数据不是指令；会使本轮按 page_context 计）。 */
  context?: Record<string, unknown>
  /** 粘贴来源提示（剪贴板 MIME / 来源 URL；会使本轮按 console_paste 计）。 */
  pastedFrom?: string
  /** 输入框中 / @ # 选中的引用（ADR-346）；不传时行为不变。 */
  refs?: readonly ChatRef[]
  /** 编辑重发 / 重新生成：从本会话中该任务所在的轮次起替换（ADR-332）。 */
  replaceFrom?: string
  /** 随消息发送的附件（已上传到工作区，ADR-431）；只发 path 与 name，其余由服务端补全。 */
  attachments?: readonly MessageAttachment[]
}

/** 一条消息的附件（ADR-431，第 21.14.7 节）：服务端补全大小、类型与图片尺寸。 */
export interface MessageAttachment {
  path: string
  name: string
  size?: number
  mediaType?: string
  kind?: 'image' | 'file' | (string & {})
  width?: number
  height?: number
}

/** 一条消息最多带的附件数（与服务端一致）。 */
export const MESSAGE_ATTACHMENTS_MAX = 10
/** 直接交给模型看的图片张数上限（ADR-432）。 */
export const MESSAGE_IMAGES_TO_MODEL_MAX = 5

export interface PersonalChatOutput {
  conversationId: string
  taskId: string
  stream: boolean
}

export interface AgentTaskError {
  reason: string
  message?: string
}

export type AgentTaskState =
  | 'queued'
  | 'running'
  | 'waiting_user'
  | 'waiting_approval'
  | 'waiting_external'
  | 'blocked'
  | 'done'
  | 'failed'
  | 'cancelled'

export interface AgentTaskItem {
  id: string
  conversationId: string
  goal: string
  state: AgentTaskState | (string & {})
  origin: string
  createdAt: string
  updatedAt: string
  error?: AgentTaskError | null
  /** 等待中任务在等什么（U12）：question / command / browser / form / confirm / approval / external。 */
  waitKind?: string
}

export interface AgentTaskTurn {
  seq: number
  state: string
  startedAt: string
  endedAt?: string | null
}

export interface AgentTaskArtifact {
  kind?: string
  name?: string
  bytes?: number
  sha256?: string
  appKey?: string
  fileId?: string
  workspacePath?: string
  [key: string]: unknown
}

export interface AgentTaskEgress {
  host: string
  bytesOut: number
  bytesIn: number
}

export interface AgentTaskDetail extends AgentTaskItem {
  turns: AgentTaskTurn[]
  artifacts: AgentTaskArtifact[] | null
  egress: AgentTaskEgress[]
  /** blocked 时中断的命令 / 操作（ADR-199）；旧后端缺失。 */
  pendingEffects?: AgentPendingEffect[]
  /** 主助理派出的子任务（ADR-469）；没有时省略。 */
  subtasks?: AgentSubtask[]
  /** 等待信息（仅等待中）：定时等待为 {type: external, id: timer, expiresAt: 唤醒时间}，后台命令为 id = shell:<execId>（ADR-473）。 */
  waitingFor?: AgentWaitingFor | null
  /** spawn_task 派出关系（ADR-473）：派出本任务的任务 ID、本任务派出的后台任务。 */
  spawnedBy?: string
  spawnedTasks?: AgentSpawnedTask[]
  /** 操作授权（GrantToken，ADR-476、481）：员工指令任务才有；active=未撤销且未过期。 */
  grant?: AgentTaskGrant
  /** 后台命令（shell_exec，ADR-473、481）：按启动顺序最近 20 个。 */
  shellJobs?: AgentShellJob[]
}

export interface AgentWaitingFor {
  type: string
  id?: string
  expiresAt?: string
}

/** spawn_task 派出的后台任务。 */
export interface AgentSpawnedTask {
  id: string
  title: string
  state: string
}

export interface AgentTaskGrant {
  active: boolean
  expiresAt: string
  revokedAt?: string
}

/** 后台命令：running → done / killed / lost。 */
export interface AgentShellJob {
  execId: string
  command: string
  description?: string
  wait: boolean
  status: 'running' | 'done' | 'killed' | 'lost' | (string & {})
  startedAt: string
  deadlineAt: string
  endedAt?: string
}

/** 子任务：标题、状态与结论（结束后给出）。 */
export interface AgentSubtask {
  id: string
  title: string
  state: string
  summary?: string
}

export interface AgentPendingEffect {
  turnSeq: number
  callId: string
  kind: 'command' | 'operation' | (string & {})
  command?: string
  capabilityId?: string
  startedAt?: string
  output?: { exitCode?: number; stdoutTail?: string; stderrHead?: string; timedOut?: boolean; endedAt?: string }
}

export interface AgentTaskListOutput {
  items: AgentTaskItem[]
  nextCursor?: string
}

export interface AgentTaskEvent {
  taskId: string
  seq: number
  at: string
  type: string
  payload: Record<string, unknown>
}

export interface AgentEventsResult {
  taskId: string
  state: string
  lastSeq: number
}

export interface AgentEventsSnapshot {
  taskId: string
  state: string
  lastSeq: number
  events?: AgentTaskEvent[]
}

export interface AgentTaskTransitionOutput {
  taskId: string
  state: string
}

/** 发送一条个人助理消息（平台能力调用；conflict/unavailable 由 ApiError 抛出，由页面给清晰文案）。 */
export async function personalChat(
  client: Caller,
  input: PersonalChatInput,
  opts: { signal?: AbortSignal; idempotencyKey?: string } = {},
): Promise<PersonalChatOutput> {
  const args: Record<string, unknown> = { message: input.message }
  if (input.conversationId) args.conversationId = input.conversationId
  if (input.scope?.caps && input.scope.caps.length > 0) args.scope = { caps: input.scope.caps }
  if (input.context && Object.keys(input.context).length > 0) args.context = input.context
  if (input.pastedFrom) args.pastedFrom = input.pastedFrom
  if (input.replaceFrom) args.replaceFrom = input.replaceFrom
  if (input.refs && input.refs.length > 0) args.refs = chatRefsForWire(input.refs)
  if (input.attachments && input.attachments.length > 0)
    args.attachments = input.attachments.map((a) => ({ path: a.path, name: a.name }))
  return client.call<PersonalChatOutput>('platform.assistant.personal.chat', args, opts)
}

/** 最近任务（platform.agent.task.list，新的在前；仅本人任务，平台管理员可看全部）。 */
export async function listAgentTasks(
  client: Caller,
  opts: { limit?: number; cursor?: string; conversationId?: string; signal?: AbortSignal } = {},
): Promise<AgentTaskListOutput> {
  const args: Record<string, unknown> = { limit: opts.limit ?? 20 }
  if (opts.cursor) args.cursor = opts.cursor
  if (opts.conversationId) args.conversationId = opts.conversationId
  return client.call<AgentTaskListOutput>('platform.agent.task.list', args, opts.signal ? { signal: opts.signal } : {})
}

/** 任务详情（platform.agent.task.get）：状态/目标/回合/错误/产出物/出网聚合。 */
export async function getAgentTask(
  client: Caller,
  taskId: string,
  opts: { signal?: AbortSignal } = {},
): Promise<AgentTaskDetail> {
  return client.call<AgentTaskDetail>('platform.agent.task.get', { taskId }, opts.signal ? { signal: opts.signal } : {})
}

/** 非流式事件快照（platform.agent.task.events follow=false）：任务详情时间线/快速查看用。 */
export async function getAgentTaskEvents(
  client: Caller,
  taskId: string,
  opts: { since?: number; signal?: AbortSignal } = {},
): Promise<AgentEventsSnapshot> {
  const args: Record<string, unknown> = { taskId, follow: false }
  if (opts.since !== undefined && opts.since > 0) args.since = opts.since
  return client.call<AgentEventsSnapshot>(
    'platform.agent.task.events',
    args,
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 提交 waiting_user 追问的回答（{taskId, answers}；answers 为问题 ID → 字符串或字符串数组）。 */
export async function answerAgentTask(
  client: Caller,
  taskId: string,
  /** 问题 ID → 回答；嵌入表单（ADR-277）为表单 ID → 字段值对象。 */
  answers: Record<string, string | string[] | Readonly<Record<string, unknown>>>,
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<AgentTaskTransitionOutput> {
  return client.call<AgentTaskTransitionOutput>('platform.agent.task.answer', { taskId, answers }, opts)
}

/**
 * 继续已阻塞（blocked）的任务（platform.agent.task.resume）：默认 acknowledgeEffects=true，
 * 表示用户已确认“检查点之后未完成但副作用结果已记录”的回合结果无误、可安全重放（B2 继续入口）；
 * 仍有未决副作用 / 检查点落后 / 缺少模型响应时后端返回 conflict（附带业务 message）。
 * 仅 blocked 可继续；非 blocked 返回 conflict。幂等键由调用方传入。
 */
export async function resumeAgentTask(
  client: Caller,
  taskId: string,
  opts: { acknowledgeEffects?: boolean; idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<AgentTaskTransitionOutput> {
  const { acknowledgeEffects, ...callOpts } = opts
  return client.call<AgentTaskTransitionOutput>(
    'platform.agent.task.resume',
    { taskId, acknowledgeEffects: acknowledgeEffects ?? true },
    callOpts,
  )
}

/** 取消任务（非终态 → cancelled；终态返回 conflict）。 */
export async function cancelAgentTask(
  client: Caller,
  taskId: string,
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<AgentTaskTransitionOutput> {
  return client.call<AgentTaskTransitionOutput>('platform.agent.task.cancel', { taskId }, opts)
}

/** 撤销任务的操作授权（platform.agent.grant.revoke，ADR-476）：之后这个任务里的写操作都先确认。 */
export async function revokeAgentGrant(
  client: Caller,
  taskId: string,
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<{ taskId: string; revoked: boolean }> {
  return client.call<{ taskId: string; revoked: boolean }>('platform.agent.grant.revoke', { taskId }, opts)
}

// ---------- 会话（platform.assistant.conversation.*，ADR-204）----------

export interface AssistantConversationItem {
  id: string
  title: string
  createdAt: string
  updatedAt: string
  lastTask?: { id: string; state: string; goal?: string; updatedAt?: string } | null
  /** 标题来源：message = 等待自动生成、auto = 已生成、user = 员工改过名（ADR-333）。 */
  titleSource?: 'message' | 'auto' | 'user' | (string & {})
}

export interface AssistantConversationMessage {
  seq: number
  role: 'user' | 'assistant' | (string & {})
  text: string
  taskId?: string | null
  createdAt: string
  /** 用户消息的附件（ADR-431）；旧消息没有。 */
  attachments?: MessageAttachment[]
}

export interface AssistantConversationTask extends Omit<AgentTaskItem, 'conversationId'> {
  waitingFor?: { type: string; id?: string; expiresAt?: string } | null
}

export interface AssistantConversationDetail {
  id: string
  title: string
  createdAt: string
  updatedAt: string
  messages: AssistantConversationMessage[]
  tasks: AssistantConversationTask[]
  /** 会话级命令许可（员工选过「本次对话内都允许」，ADR-242）；没有时省略。 */
  commandRule?: AssistantCommandRule | null
}

export interface AssistantCommandRule {
  allowCommands: boolean
  grantedAt?: string
}

/** 我的个人助理对话（新的在前）。 */
export async function listAssistantConversations(
  client: Caller,
  opts: { limit?: number; q?: string; signal?: AbortSignal } = {},
): Promise<{ items: AssistantConversationItem[] }> {
  // q：按标题搜索（r8rail，ADR-424）；空白等于不搜索
  const q = opts.q?.trim() ?? ''
  return client.call<{ items: AssistantConversationItem[] }>(
    'platform.assistant.conversation.list',
    { limit: opts.limit ?? 30, ...(q ? { q } : {}) },
    opts.signal ? { signal: opts.signal } : {},
  )
}

export type ConversationDayKey = 'today' | 'yesterday' | 'earlier'

const DAY_MS = 24 * 60 * 60 * 1000

/**
 * 对话列表按本地日期分组：今天 / 昨天 / 更早（r8rail，ADR-424；桌面侧栏与手机助理首页共用）。
 * 组内保持传入顺序（服务端按更新时间降序），空组省略；时间无效的归入更早。
 */
export function conversationDayGroups<T extends { updatedAt: string }>(
  items: readonly T[],
  now: Date,
): Array<{ key: ConversationDayKey; items: T[] }> {
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const buckets: Record<ConversationDayKey, T[]> = { today: [], yesterday: [], earlier: [] }
  for (const c of items) {
    const t = Date.parse(c.updatedAt)
    const key: ConversationDayKey = !Number.isFinite(t)
      ? 'earlier'
      : t >= today
        ? 'today'
        : t >= today - DAY_MS
          ? 'yesterday'
          : 'earlier'
    buckets[key].push(c)
  }
  return (['today', 'yesterday', 'earlier'] as const).flatMap((key) =>
    buckets[key].length > 0 ? [{ key, items: buckets[key] }] : [],
  )
}

/** 一段对话的消息与任务（刷新后以服务端为准重建对话）。 */
export async function getAssistantConversation(
  client: Caller,
  conversationId: string,
  opts: { signal?: AbortSignal } = {},
): Promise<AssistantConversationDetail> {
  return client.call<AssistantConversationDetail>(
    'platform.assistant.conversation.get',
    { conversationId },
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 重命名对话。 */
export async function renameAssistantConversation(
  client: Caller,
  conversationId: string,
  title: string,
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<{ id: string; title: string }> {
  return client.call<{ id: string; title: string }>(
    'platform.assistant.conversation.rename',
    { conversationId, title },
    opts,
  )
}

/** 撤销本对话的「本次对话内都允许」命令许可（之后执行命令重新询问）。 */
export async function revokeCommandRule(
  client: Caller,
  conversationId: string,
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<{ conversationId: string; revoked: boolean }> {
  return client.call<{ conversationId: string; revoked: boolean }>(
    'platform.assistant.command_rule.revoke',
    { conversationId },
    opts,
  )
}

// ---------- 工作区文件（platform.assistant.file.*，ADR-206）----------

export interface AssistantFileItem {
  path: string
  name: string
  bytes: number
  mime: string
  modifiedAt: string
  previewable: boolean
  source: 'workspace' | 'artifact' | (string & {})
  taskId?: string | null
  appFile?: { app: string; fileId: string } | null
  /** 带 taskId 列出时：任务期间新建 / 修改（ADR-348）。 */
  change?: 'created' | 'modified' | (string & {})
  /** 来源角色（ADR-362）：交付 / 改动了员工的文件 / 助理过程文件。 */
  role?: AssistantFileRole
}

/** 文件来源角色（ADR-362）。 */
export type AssistantFileRole = 'deliverable' | 'edited' | 'process' | (string & {})

export interface AssistantFileList {
  workspace: { available: boolean; reason?: string }
  items: AssistantFileItem[]
  truncated: boolean
  /** 默认视图隐藏的助理过程文件数（all=true 时为 0，ADR-362）。 */
  hiddenCount?: number
  /** 其中升级整理时收起的历史过程文件数（"我的文件"一次性提示）。 */
  legacyHiddenCount?: number
}

export interface AssistantFileContent {
  path: string
  name: string
  bytes: number
  mime: string
  modifiedAt: string
  contentBase64: string
}

/** 工作区文件（可按任务过滤）；助理电脑未启用时只返回任务产物清单。 */
export async function listAssistantFiles(
  client: Caller,
  opts: { taskId?: string; limit?: number; all?: boolean; signal?: AbortSignal } = {},
): Promise<AssistantFileList> {
  const args: Record<string, unknown> = {}
  if (opts.taskId) args.taskId = opts.taskId
  if (opts.limit) args.limit = opts.limit
  if (opts.all) args.all = true
  return client.call<AssistantFileList>(
    'platform.assistant.file.list',
    args,
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 读取工作区文件内容（base64，≤ 20 MB）。 */
export async function getAssistantFile(
  client: Caller,
  path: string,
  opts: { signal?: AbortSignal } = {},
): Promise<AssistantFileContent> {
  return client.call<AssistantFileContent>(
    'platform.assistant.file.get',
    { path },
    opts.signal ? { signal: opts.signal } : {},
  )
}

/** 上传到工作区 uploads/（≤ 2 MB；同名自动改名）。 */
export async function uploadAssistantFile(
  client: Caller,
  input: { name: string; contentBase64: string; dir?: string },
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<AssistantFileItem> {
  return client.call<AssistantFileItem>('platform.assistant.file.upload', { ...input }, opts)
}

/** 删除工作区文件。 */
export async function deleteAssistantFile(
  client: Caller,
  path: string,
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<{ path: string; deleted: boolean }> {
  return client.call<{ path: string; deleted: boolean }>('platform.assistant.file.delete', { path }, opts)
}

/** 上传大小上限（与后端一致）。 */
export const ASSISTANT_UPLOAD_MAX_BYTES = 2 * 1024 * 1024

// ---------- 可用性（platform.assistant.status 的 personal 段，ADR-203）----------

export interface AssistantStatusOutput {
  configured: boolean
  personal?: {
    available: boolean
    reason?: 'disabled' | 'not_configured' | (string & {})
    /** 个人助理当前选用的模型能直接看图（ADR-430）；旧后端缺失。 */
    seesImages?: boolean
  }
}

export async function getAssistantStatus(
  client: Caller,
  opts: { signal?: AbortSignal } = {},
): Promise<AssistantStatusOutput> {
  return client.call<AssistantStatusOutput>('platform.assistant.status', {}, opts.signal ? { signal: opts.signal } : {})
}

/** 中断的命令重新执行 / 跳过（platform.agent.task.resolve_effect，ADR-199）。 */
export async function resolveAgentTaskEffect(
  client: Caller,
  taskId: string,
  action: 'rerun' | 'skip',
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<{ taskId: string; state: string }> {
  return client.call<{ taskId: string; state: string }>('platform.agent.task.resolve_effect', { taskId, action }, opts)
}

/** 删除本人会话；有未结束任务时 conflict，details.activeTaskIds 列出这些任务。 */
export async function deleteAssistantConversation(
  client: Caller,
  conversationId: string,
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<unknown> {
  return client.call('platform.assistant.conversation.delete', { conversationId }, opts)
}

// ---------- 本人运行环境（platform.runtime.mine，ADR-188）----------

export interface MyRuntimeOutput {
  enabled: boolean
  /** 未启用 / 不可用时的业务说明（后端给出）。 */
  reason?: string
  workspace: { usedMB: number; limitMB: number; full: boolean }
  /** 本人生效的资源限额（ADR-462）：CPU 毫核、内存 MB、工作区上限 MB。 */
  limits?: { cpuMillis: number; memoryMB: number; workspaceMB: number }
  runtimes: Array<{
    id: string
    sessionId?: string
    state: string
    lastActiveAt?: string
    expiresAt?: string
    usedMB?: number
    limitMB?: number
  }>
}

export async function getMyRuntime(client: Caller, opts: { signal?: AbortSignal } = {}): Promise<MyRuntimeOutput> {
  return client.call<MyRuntimeOutput>('platform.runtime.mine', {}, opts.signal ? { signal: opts.signal } : {})
}

export type TaskStreamEvent =
  | { type: 'task_event'; event: AgentTaskEvent }
  | { type: 'result'; result: AgentEventsResult }

export interface StreamTaskEventsOptions {
  /** 只接收 seq 大于该值的事件（断线重连补齐）；首次订阅为 0。 */
  since?: number
  signal?: AbortSignal
  baseUrl?: string
  transport?: Transport
}

function parseTaskEvent(data: string): AgentTaskEvent | undefined {
  const json = parseJsonText(data)
  if (!isRecord(json)) return undefined
  const taskId = str(json.taskId)
  const seq = num(json.seq)
  const at = str(json.at)
  const type = str(json.type)
  if (!taskId || seq === undefined || !at || !type) return undefined
  const payload = isRecord(json.payload) ? json.payload : {}
  return { taskId, seq, at, type, payload }
}

function parseEventsResult(data: string): AgentEventsResult | undefined {
  const json = parseJsonText(data)
  if (!isRecord(json)) return undefined
  const taskId = str(json.taskId)
  const state = str(json.state)
  const lastSeq = num(json.lastSeq)
  if (!taskId || !state || lastSeq === undefined) return undefined
  return { taskId, state, lastSeq }
}

function parseSnapshot(json: unknown): AgentEventsSnapshot | undefined {
  if (!isRecord(json)) return undefined
  const taskId = str(json.taskId)
  const state = str(json.state)
  const lastSeq = num(json.lastSeq)
  if (!taskId || !state || lastSeq === undefined) return undefined
  const events = Array.isArray(json.events)
    ? json.events
        .map((e) => {
          if (!isRecord(e)) return undefined
          const evTask = str(e.taskId)
          const seq = num(e.seq)
          const at = str(e.at)
          const type = str(e.type)
          if (!evTask || seq === undefined || !at || !type) return undefined
          return { taskId: evTask, seq, at, type, payload: isRecord(e.payload) ? e.payload : {} }
        })
        .filter((e): e is AgentTaskEvent => e !== undefined)
    : []
  return { taskId, state, lastSeq, events }
}

/**
 * 订阅个人助理任务的事件流（platform.agent.task.events，SSE + follow=true）：
 * - `event: task_event` → 逐条产出 { type: 'task_event', event }；
 * - `event: result` → 产出 { type: 'result', result } 并结束（任务进入终态）；
 * - 流开始前失败（4xx/5xx JSON）→ 抛 ApiError（如 not_found/forbidden）；流中 `event: error` → 抛 ApiError；
 * - 网络中断 → 抛 ApiError(0, unavailable, retryable=true)，由调用方带 since 重连；
 * - 调用方 abort → 原样抛出 AbortError。
 */
export async function* streamTaskEvents(
  taskId: string,
  opts: StreamTaskEventsOptions = {},
): AsyncGenerator<TaskStreamEvent> {
  const base = trimTrailingSlashes(opts.baseUrl ?? '')
  const transport = opts.transport ?? defaultTransport
  const init: RequestInit = {
    method: 'POST',
    headers: { Accept: 'text/event-stream', 'Content-Type': 'application/json' },
    credentials: 'same-origin',
    cache: 'no-store',
    body: JSON.stringify({ taskId, since: opts.since ?? 0, follow: true }),
  }
  if (opts.signal) init.signal = opts.signal
  const res = await streamCall(transport, `${base}/api/call/platform.agent.task.events`, init)
  if (res.type === 'json') {
    // 兼容：服务端在流开始前结束时按普通 JSON 返回快照（follow=false 或终态即时返回）。
    const snap = parseSnapshot(res.json)
    if (snap) {
      for (const event of snap.events ?? []) yield { type: 'task_event', event }
      yield { type: 'result', result: { taskId: snap.taskId, state: snap.state, lastSeq: snap.lastSeq } }
      return
    }
    throw errorFromResponse(500, { code: 'internal', message: '响应不是有效的事件流' })
  }
  if (!res.body) return
  for await (const { event, data } of parseSse(decodeSseBody(res.body))) {
    if (event === 'task_event') {
      const ev = parseTaskEvent(data)
      if (ev) yield { type: 'task_event', event: ev }
    } else if (event === 'result') {
      const result = parseEventsResult(data)
      if (result) yield { type: 'result', result }
      return
    } else if (event === 'error') {
      throw errorFromResponse(200, parseJsonText(data), res.requestId)
    }
  }
}
