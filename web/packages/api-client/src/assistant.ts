// AI 配置助手 <app>.assistant.chat（规格第 14 章；P1，Tier hidden，只在界面暴露，第 10.4.2 节）。
//
// 与后端约定的能力：
// - <app>.assistant.status → {configured}；
// - <app>.assistant.conversation.list → {items} / conversation.get → 会话 / conversation.delete ← {conversationId}；
// - <app>.assistant.chat ← {conversationId?, message}：发送一轮。请求头 Accept: text/event-stream 时以 SSE 逐条返回事件
//   （event 名 = 事件类型，data = JSON；第 10.11 节）。
//   后端也可以直接返回 application/json 的完整一轮回复 {conversationId, message}，前端按同样的事件序列处理。
// - 错误（含 "助手未配置" 的 unavailable）在流开始前以普通错误结构返回；流开始后以 event: error 返回。
// - 助手的工具调用以当前用户身份执行（第 14.1 节）；需要人工确认时 tool_result 带 confirmation，
//   由用户在同一浏览器会话的确认页完成（第 10.6.2 节第 1 条）。
import type { ApiClient } from './client.ts'
import { type ConfirmationGuide, type ErrorBody, errorFromResponse } from './errors.ts'
import { isRecord, asString as str } from './json.ts'
import type { DraftPlanOutput } from './platform.ts'
import { trimTrailingSlashes } from './url.ts'
import { decodeSseBody, parseSse, streamCall } from './sse.ts'
import { defaultTransport, type Transport } from './transport.ts'

// parseSse 原从本文件导出；实现迁至 sse.ts，这里重导出保持既有导入路径兼容。
export { parseSse } from './sse.ts'

/** <app>.assistant.status 的输出：模型接入参数是否完整（第 14.2 节）。 */
export interface AssistantStatus {
  configured: boolean
  model?: string
}

/** 会话摘要（<app>.assistant.conversation.list）。 */
export interface AssistantConversationSummary {
  id: string
  title: string
  createdAt?: string
  updatedAt: string
}

/** 变更类型。 */
export type DslChangeType = 'added' | 'removed' | 'modified'

/** 变更项分组（第 14.3.3 节）：数据模型、权限、流程、界面、设置、集成。 */
export type DslChangeGroup = 'model' | 'permission' | 'flow' | 'ui' | 'settings' | 'integration'

/** 提议中的一个资源级变更项（第 14.5.1 节；后端 assistant.ProposalItem）。 */
export interface ProposalItem {
  /** "<Kind>/<name>"。 */
  id: string
  kind: string
  name: string
  /** 资源稳定 ID（修改、删除项；新增项可能没有）。 */
  resourceId?: string
  title: string
  group: DslChangeGroup
  change: DslChangeType
  /** 资源完整 YAML（新增项没有 before，删除项没有 after）。 */
  before?: string
  after?: string
  /** sha256(after) 的十六进制：草稿中该资源文本的哈希等于它时该项 "已接受"（第 14.3.3 节）。 */
  afterHash?: string
  /** 依赖的其他项 id。 */
  requires: string[]
}

export interface DslValidationError {
  /** "<Kind>/<name>"。 */
  resource?: string
  line?: number
  column?: number
  message: string
}

/** 变更提议（v2，第 14.3 节第 ⑦ 步、第 14.5.1 节）：草稿由用户逐项接受时写入，助手不保存。 */
export interface DslProposal {
  /** "<conversationId>:<seq>"。 */
  id: string
  summary: string
  /** 生成时的草稿（无草稿时为发布版本）哈希：接受时作为 draft.save 的 ifContentHash；与当前草稿不一致时提议过期。 */
  baseContentHash: string
  /** 候选（接受全部项后的草稿）哈希。 */
  candidateHash: string
  items: ProposalItem[]
  /** 最后一次候选校验的诊断。 */
  validation: { errors: DslValidationError[]; warnings: DslValidationError[] }
  /** 与 <app>.dsl.draft.plan 对候选的输出一致；候选有错误时为 null。 */
  plan: DraftPlanOutput | null
  /** 自动修复的轮数。 */
  fixRounds: number
  /** 发布用的能力 ID（<app>.dsl.publish），由用户在界面上调用。 */
  publishCapability: string
  /** 新建应用按 "完整应用" 的定义尚缺的各项（第 14.4 节）；完整时省略。 */
  incomplete?: string[]
  /** 形成提议后中断本轮的错误（ADR-037）：本轮未完成，提议为已累积的部分。 */
  interrupted?: ErrorBody
}

/** AI 追问中的一个问题（ask_user，第 14.3.1 节）。 */
export interface AssistantQuestion {
  id: string
  text: string
  options?: string[]
  multiple?: boolean
  allowOther?: boolean
}

/** chat 的 answers 输入中的一项（第 14.5.1 节）。 */
export interface AssistantAnswer {
  questionId: string
  choices: string[]
  other?: string
}

/** 把追问卡片的回答（问题 id → 选中的选项与自填文字）转换为 chat 的 answers：选项进 choices，其余合并为 other。 */
export function answersInput(
  questions: readonly AssistantQuestion[],
  answers: Readonly<Record<string, readonly string[]>>,
): AssistantAnswer[] {
  return questions.map((q) => {
    const vals = (answers[q.id] ?? []).map((v) => v.trim()).filter((v) => v !== '')
    const opts = new Set(q.options ?? [])
    const choices = vals.filter((v) => opts.has(v))
    const other = vals.filter((v) => !opts.has(v)).join('；')
    return other ? { questionId: q.id, choices, other } : { questionId: q.id, choices }
  })
}

/** 已保存的消息内容片段。 */
export type AssistantPart =
  | { type: 'text'; text: string }
  | {
      type: 'tool_call'
      id: string
      /** 发给模型的工具名，已去掉 <app>. 前缀（第 10.2 节）。 */
      tool: string
      args: unknown
      ok?: boolean
      result?: unknown
      error?: ErrorBody
      confirmation?: ConfirmationGuide
    }
  | { type: 'proposal'; proposal: DslProposal }
  | { type: 'question'; questions: AssistantQuestion[] }

export interface AssistantMessage {
  id: string
  role: 'user' | 'assistant'
  createdAt: string
  parts: AssistantPart[]
}

/** <app>.assistant.conversation.get 的输出。 */
export interface AssistantConversation {
  id: string
  title: string
  createdAt?: string
  updatedAt?: string
  messages: AssistantMessage[]
}

/** 非流式时 <app>.assistant.chat 的完整输出。 */
export interface AssistantChatOutput {
  conversationId: string
  message: AssistantMessage
  stopReason?: 'end_turn' | 'tool_use' | 'max_tokens' | 'refusal' | 'limit' | 'validation_failed'
  usage?: { inputTokens?: number; outputTokens?: number }
}

/** 流式事件。 */
export type AssistantStreamEvent =
  | { type: 'conversation'; conversationId: string; title?: string }
  | { type: 'text_delta'; delta: string }
  | { type: 'tool_call'; id: string; tool: string; args: unknown }
  | {
      type: 'tool_result'
      id: string
      ok: boolean
      result?: unknown
      error?: ErrorBody
      confirmation?: ConfirmationGuide
    }
  | { type: 'proposal'; proposal: DslProposal }
  | { type: 'question'; questions: AssistantQuestion[] }
  /** 自动修复循环开始新的一轮（v2）：界面显示 "正在修复第 n 轮（m 个问题）"；truncated 表示由输出截断引起（ADR-032）。 */
  | { type: 'fix_round'; round: number; errors: number; truncated?: boolean }
  /** 一次 propose_changes 已校验（分批提交的第 n 批，ADR-035）。 */
  | { type: 'batch'; batch: number; final: boolean; errors: number; pending: number }
  /** 平台要求模型继续本轮（输出截断、以文本结束但仍有错误、新建应用不完整，ADR-035）。 */
  | { type: 'continue_round'; round: number; max: number; reason: ContinueReason }
  | { type: 'done'; messageId?: string }
  | { type: 'error'; error: ErrorBody }

/** 自动续写的原因（ADR-035）。 */
export type ContinueReason = 'truncated' | 'errors' | 'incomplete'

/** 助手的对话模式（第 14.10 节、ADR-056）。 */
export type AssistantMode = 'build' | 'data'

export interface AssistantSendInput {
  /** 为空时新建会话；第一条事件 conversation 返回新会话 ID。 */
  conversationId?: string
  /** 只有 answers 时可为空串。 */
  message: string
  /** 对话模式（第 14.10 节）：build（默认，构建助手）或 data（应用站点的数据问答，只用本人有权的查询与统计）。 */
  mode?: AssistantMode
  /** 允许助手调用数据查询工具（第 14.4 节；默认只用建模工具）。 */
  allowDataQuery?: boolean
  /** 回答上一轮的追问（v2）。 */
  answers?: AssistantAnswer[]
  /** 允许助手在测试版写入示例数据（v2，第 14.9 节）。 */
  allowTestWrites?: boolean
}

export interface AssistantApi {
  status(app: string): Promise<AssistantStatus>
  list(app: string): Promise<AssistantConversationSummary[]>
  get(app: string, conversationId: string): Promise<AssistantConversation>
  remove(app: string, conversationId: string): Promise<void>
  /** 发送一条用户消息，逐条产出助手的流式事件。 */
  send(app: string, input: AssistantSendInput, signal?: AbortSignal): AsyncIterable<AssistantStreamEvent>
}

export interface AssistantApiOptions {
  client: ApiClient
  baseUrl?: string
  transport?: Transport
}

const APP_KEY = /^[a-z0-9_]+$/

function errorBody(v: unknown): ErrorBody {
  // 复用统一错误结构的解析规则（第 10.5.1 节）
  return errorFromResponse(0, v).body
}

function confirmationGuide(v: unknown): ConfirmationGuide | undefined {
  if (!isRecord(v)) return undefined
  const confirmationId = str(v.confirmationId)
  const confirmUrl = str(v.confirmUrl)
  const expiresAt = str(v.expiresAt)
  return confirmationId && confirmUrl && expiresAt ? { confirmationId, confirmUrl, expiresAt } : undefined
}

const GROUPS: Readonly<Record<string, DslChangeGroup>> = {
  Object: 'model',
  Role: 'permission',
  Workflow: 'flow',
  Approval: 'flow',
  Action: 'flow',
  Script: 'flow',
  Form: 'ui',
  View: 'ui',
  Navigation: 'ui',
  Prompt: 'integration',
  Connector: 'integration',
}
const GROUP_NAMES = new Set<string>(['model', 'permission', 'flow', 'ui', 'settings', 'integration'])

function proposalItem(r: Record<string, unknown>): ProposalItem | undefined {
  const kind = str(r.kind)
  const name = str(r.name)
  const change = r.change
  if (!kind || !name || (change !== 'added' && change !== 'removed' && change !== 'modified')) return undefined
  const group = str(r.group)
  const p: ProposalItem = {
    id: str(r.id) || `${kind}/${name}`,
    kind,
    name,
    title: str(r.title) ?? '',
    group: group && GROUP_NAMES.has(group) ? (group as DslChangeGroup) : (GROUPS[kind] ?? 'settings'),
    change,
    requires: Array.isArray(r.requires) ? r.requires.filter((x): x is string => typeof x === 'string') : [],
  }
  const rid = str(r.resourceId)
  if (rid) p.resourceId = rid
  const before = str(r.before)
  if (before !== undefined) p.before = before
  const after = str(r.after)
  if (after !== undefined) p.after = after
  const h = str(r.afterHash)
  if (h) p.afterHash = h
  return p
}

function diagnostics(v: unknown): DslValidationError[] {
  return Array.isArray(v) ? (v.filter((e) => isRecord(e) && typeof e.message === 'string') as DslValidationError[]) : []
}

function proposal(v: unknown): DslProposal | undefined {
  if (!isRecord(v)) return undefined
  const items = Array.isArray(v.items)
    ? v.items.filter(isRecord).flatMap((r) => {
        const i = proposalItem(r)
        return i ? [i] : []
      })
    : []
  const val = isRecord(v.validation) ? v.validation : {}
  return {
    id: str(v.id) ?? '',
    summary: str(v.summary) ?? '',
    baseContentHash: str(v.baseContentHash) ?? '',
    candidateHash: str(v.candidateHash) ?? '',
    items,
    validation: { errors: diagnostics(val.errors), warnings: diagnostics(val.warnings) },
    plan: isRecord(v.plan) ? (v.plan as unknown as DraftPlanOutput) : null,
    fixRounds: typeof v.fixRounds === 'number' ? v.fixRounds : 0,
    publishCapability: str(v.publishCapability) ?? '',
    ...(Array.isArray(v.incomplete) && v.incomplete.length > 0
      ? { incomplete: v.incomplete.filter((x): x is string => typeof x === 'string') }
      : {}),
    ...(isRecord(v.interrupted) ? { interrupted: errorBody(v.interrupted) } : {}),
  }
}

function questions(v: unknown): AssistantQuestion[] {
  if (!Array.isArray(v)) return []
  return v.filter(isRecord).flatMap((q): AssistantQuestion[] => {
    const id = str(q.id)
    const text = str(q.text)
    if (!id || !text) return []
    const out: AssistantQuestion = { id, text }
    if (Array.isArray(q.options)) out.options = q.options.filter((o): o is string => typeof o === 'string')
    if (q.multiple === true) out.multiple = true
    if (q.allowOther === true) out.allowOther = true
    return [out]
  })
}

/** 把一条 SSE 事件解析为助手事件；未知事件或结构不符时返回 undefined（忽略）。 */
export function parseAssistantEvent(event: string, data: string): AssistantStreamEvent | undefined {
  let d: unknown
  try {
    d = JSON.parse(data)
  } catch {
    return undefined
  }
  if (!isRecord(d)) return undefined
  switch (event) {
    case 'conversation': {
      const conversationId = str(d.conversationId)
      if (!conversationId) return undefined
      const title = str(d.title)
      return title === undefined
        ? { type: 'conversation', conversationId }
        : { type: 'conversation', conversationId, title }
    }
    case 'text_delta': {
      const delta = str(d.delta)
      return delta === undefined ? undefined : { type: 'text_delta', delta }
    }
    case 'tool_call': {
      const id = str(d.id)
      const tool = str(d.tool)
      return id && tool ? { type: 'tool_call', id, tool, args: d.args ?? {} } : undefined
    }
    case 'tool_result': {
      const id = str(d.id)
      if (!id) return undefined
      const e: Extract<AssistantStreamEvent, { type: 'tool_result' }> = { type: 'tool_result', id, ok: d.ok === true }
      if ('result' in d) e.result = d.result
      if (d.error !== undefined) e.error = errorBody(d.error)
      const c = confirmationGuide(d.confirmation)
      if (c) e.confirmation = c
      return e
    }
    case 'proposal': {
      const p = proposal(d.proposal)
      return p ? { type: 'proposal', proposal: p } : undefined
    }
    case 'question': {
      const qs = questions(d.questions)
      return qs.length > 0 ? { type: 'question', questions: qs } : undefined
    }
    case 'fix_round':
      return typeof d.round === 'number'
        ? {
            type: 'fix_round',
            round: d.round,
            errors: typeof d.errors === 'number' ? d.errors : 0,
            ...(d.truncated === true ? { truncated: true } : {}),
          }
        : undefined
    case 'batch':
      return typeof d.batch === 'number'
        ? {
            type: 'batch',
            batch: d.batch,
            final: d.final === true,
            errors: typeof d.errors === 'number' ? d.errors : 0,
            pending: typeof d.pending === 'number' ? d.pending : 0,
          }
        : undefined
    case 'continue_round':
      return typeof d.round === 'number' &&
        (d.reason === 'truncated' || d.reason === 'errors' || d.reason === 'incomplete')
        ? { type: 'continue_round', round: d.round, max: typeof d.max === 'number' ? d.max : 0, reason: d.reason }
        : undefined
    case 'done': {
      const messageId = str(d.messageId)
      return messageId ? { type: 'done', messageId } : { type: 'done' }
    }
    case 'error':
      return { type: 'error', error: errorBody(d) }
    default:
      return undefined
  }
}

/** 把非流式的完整一轮回复转换为与流式相同的事件序列。 */
export function assistantMessageEvents(out: {
  conversationId: string
  message: AssistantMessage
}): AssistantStreamEvent[] {
  const ev: AssistantStreamEvent[] = [{ type: 'conversation', conversationId: out.conversationId }]
  for (const p of out.message.parts) {
    if (p.type === 'text') ev.push({ type: 'text_delta', delta: p.text })
    else if (p.type === 'proposal') ev.push({ type: 'proposal', proposal: p.proposal })
    else if (p.type === 'question') ev.push({ type: 'question', questions: p.questions })
    else {
      ev.push({ type: 'tool_call', id: p.id, tool: p.tool, args: p.args })
      if (p.ok !== undefined || p.error || p.confirmation) {
        const r: Extract<AssistantStreamEvent, { type: 'tool_result' }> = {
          type: 'tool_result',
          id: p.id,
          ok: p.ok === true,
        }
        if ('result' in p) r.result = p.result
        if (p.error) r.error = p.error
        if (p.confirmation) r.confirmation = p.confirmation
        ev.push(r)
      }
    }
  }
  ev.push({ type: 'done', messageId: out.message.id })
  return ev
}

export function createAssistantApi(opts: AssistantApiOptions): AssistantApi {
  const { client } = opts
  const base = trimTrailingSlashes(opts.baseUrl ?? '')
  const transport = opts.transport ?? defaultTransport
  const cap = (app: string, name: string) => {
    if (!APP_KEY.test(app)) throw new TypeError(`非法的应用标识：${app}`)
    return `${app}.assistant.${name}`
  }

  return {
    status: async (app) => client.call<AssistantStatus>(cap(app, 'status')),
    async list(app) {
      const out = await client.call<{ items?: AssistantConversationSummary[] }>(cap(app, 'conversation.list'))
      return out?.items ?? []
    },
    get: async (app, conversationId) =>
      client.call<AssistantConversation>(cap(app, 'conversation.get'), { conversationId }),
    async remove(app, conversationId) {
      await client.call(cap(app, 'conversation.delete'), { conversationId })
    },
    async *send(app, input, signal) {
      const capability = cap(app, 'chat')
      const init: RequestInit = {
        method: 'POST',
        headers: { Accept: 'text/event-stream, application/json', 'Content-Type': 'application/json' },
        credentials: 'same-origin',
        cache: 'no-store',
        body: JSON.stringify(input),
      }
      if (signal) init.signal = signal
      const res = await streamCall(transport, `${base}/api/call/${capability}`, init)
      if (res.type === 'json') {
        const json = res.json
        if (!isRecord(json) || !isRecord(json.message) || typeof json.conversationId !== 'string') {
          throw errorFromResponse(500, { code: 'internal', message: '响应不是有效的助手回复' })
        }
        yield* assistantMessageEvents(json as { conversationId: string; message: AssistantMessage })
        return
      }
      if (!res.body) return
      for await (const { event, data } of parseSse(decodeSseBody(res.body))) {
        const e = parseAssistantEvent(event, data)
        if (e) yield e
      }
    },
  }
}
