// 企业机器人（第 23 章 6.2、5.7.5，ADR-391～396）：公司的公共答疑窗口，只读管理员绑定的知识库。
// 管理后台「集成 → 企业机器人」：列表、新建向导、详情（配置 / 试用 / 对话记录 / 没答上来的问题）、赞踩与按天用量。
import type { ApiClient } from './client.ts'
import { errorFromResponse } from './errors.ts'
import { isRecord } from './json.ts'
import { decodeSseBody, parseJsonText, parseSse, streamCall } from './sse.ts'
import { defaultTransport, type Transport } from './transport.ts'

type Caller = Pick<ApiClient, 'call'>
type CallOpts = { idempotencyKey?: string; signal?: AbortSignal }

export type BotAudience = 'internal' | 'external'
export type BotChannelKind = 'wecom' | 'feishu' | 'dingtalk' | 'web' | 'mp'
export type BotChannelStatus = 'off' | 'pending' | 'connected' | 'error'

export interface Bot {
  id: string
  name: string
  avatar: string
  intro: string
  greeting: string
  persona: string
  /** 空串为平台默认模型。 */
  modelKey: string
  fallbackText: string
  departmentId?: string
  departmentName: string
  audience: BotAudience
  enabled: boolean
  createdAt: string
  updatedAt: string
}

export interface BotListItem extends Bot {
  kbs: number
  channels: { kind: BotChannelKind; enabled: boolean; status: BotChannelStatus }[]
  questions7d: number
  unanswered7d: number
  openGaps: number
}

export interface BotKbRef {
  id: string
  name: string
  description: string
  pages: number
}

export interface BotChannelField {
  key: string
  label: string
  secret?: boolean
  required?: boolean
  placeholder?: string
}

/** 渠道定义（后端 botChannelKinds）：配置项、在对方后台要做的事、所需企业应用。 */
export interface BotChannelKindDef {
  kind: BotChannelKind
  title: string
  summary: string
  /** feishu / dingtalk：选择对应身份源；wecom_bot / wechat_mp：「企业应用」页的单项凭据。 */
  appKind?: 'feishu' | 'dingtalk' | 'wecom_bot' | 'wechat_mp'
  fields: BotChannelField[]
  steps: string[]
  streaming: boolean
  publicUrl?: boolean
}

export interface BotChannel {
  id: string
  kind: BotChannelKind
  enabled: boolean
  enterpriseAppId?: string
  enterpriseAppName: string
  config: Record<string, string>
  secretsSet: string[]
  status: BotChannelStatus
  lastError: string
  statusAt?: string
  updatedAt: string
}

export interface BotEnterpriseApp {
  kind: 'feishu' | 'dingtalk' | 'wecom_bot' | 'wechat_mp'
  id?: string
  name: string
  configured: boolean
  enabled: boolean
  appId?: string
}

export interface BotModelChoice {
  key: string
  title: string
  model: string
}

export interface BotDetail {
  bot: Bot
  kbs: BotKbRef[]
  channels: BotChannel[]
  channelKinds: BotChannelKindDef[]
  enterpriseApps: BotEnterpriseApp[]
  models: BotModelChoice[]
}

export interface BotInput {
  name?: string
  avatar?: string
  intro?: string
  greeting?: string
  persona?: string
  modelKey?: string
  fallbackText?: string
  departmentId?: string | null
  audience?: BotAudience
  enabled?: boolean
  kbIds?: string[]
}

export interface BotCitation {
  kbId: string
  kbName?: string
  path: string
  title: string
  link: string
}

export interface BotTrialResult {
  messageId?: string
  text: string
  citations: BotCitation[]
  answered: boolean
  /** 出错原因（给管理员看；提问人看到的是 text 里的业务化提示）。 */
  error?: string
}

export type BotTrialEvent = { type: 'delta'; text: string } | { type: 'result'; result: BotTrialResult }

export interface BotConversationItem {
  id: string
  channel: BotChannelKind | 'trial'
  peer: string
  isGroup: boolean
  createdAt: string
  lastAt: string
  questions: number
  unanswered: number
  up: number
  down: number
  lastQuestion: string
}

export interface BotMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  createdAt: string
  citations?: BotCitation[]
  answered?: boolean
  error?: string
  feedback?: -1 | 0 | 1
  gapStatus?: '' | 'open' | 'converted' | 'ignored'
  inputTokens?: number
  outputTokens?: number
  cost?: string
  latencyMs?: number
}

export type BotGapStatus = 'open' | 'converted' | 'ignored'

export interface BotGap {
  id: string
  botId: string
  botName: string
  question: string
  answer: string
  channel: BotChannelKind | 'trial'
  /** unanswered 没查到；disliked 被点踩；error 出错。 */
  reason: 'unanswered' | 'disliked' | 'error'
  status: BotGapStatus
  conversationId: string
  createdAt: string
  kbId?: string
  kbName?: string
}

export interface BotStatsDay {
  day: string
  questions: number
  answered: number
  unanswered: number
  up: number
  down: number
  modelCalls: number
  inputTokens: number
  outputTokens: number
  cost: string
}

export interface BotStats {
  days: BotStatsDay[]
  totals: Omit<BotStatsDay, 'day'>
}

export const BOT_LIST_KEY = ['platform.bot.list'] as const
export const botKey = (id: string) => ['platform.bot.get', id] as const
export const botGapsKey = (scope: { botId?: string; kbId?: string }, status: BotGapStatus = 'open') =>
  ['platform.bot.gap.list', scope.botId ?? '', scope.kbId ?? '', status] as const

export function listBots(client: Caller, opts: CallOpts = {}): Promise<{ items: BotListItem[] }> {
  return client.call('platform.bot.list', {}, opts)
}

export function getBot(client: Caller, id: string, opts: CallOpts = {}): Promise<BotDetail> {
  return client.call('platform.bot.get', { id }, opts)
}

export function createBot(client: Caller, input: BotInput & { name: string }, opts: CallOpts = {}): Promise<Bot> {
  return client.call('platform.bot.create', { ...input }, opts)
}

export function updateBot(client: Caller, input: BotInput & { id: string }, opts: CallOpts = {}): Promise<Bot> {
  return client.call('platform.bot.update', { ...input }, opts)
}

export function deleteBot(client: Caller, id: string, opts: CallOpts = {}): Promise<{ id: string; deleted: boolean }> {
  return client.call('platform.bot.delete', { id }, opts)
}

export function saveBotChannel(
  client: Caller,
  input: {
    botId: string
    kind: BotChannelKind
    enabled?: boolean
    enterpriseAppId?: string | null
    config?: Record<string, string>
    secrets?: Record<string, string>
  },
  opts: CallOpts = {},
): Promise<BotChannel> {
  const args: Record<string, unknown> = { ...input }
  if (input.secrets) {
    const secrets = Object.fromEntries(Object.entries(input.secrets).filter(([, v]) => v.trim() !== ''))
    if (Object.keys(secrets).length > 0) args.secrets = secrets
    else delete args.secrets
  }
  return client.call('platform.bot.channel.save', args, opts)
}

export function listBotConversations(
  client: Caller,
  input: { botId: string; channel?: string; q?: string; before?: string; limit?: number },
  opts: CallOpts = {},
): Promise<{ items: BotConversationItem[]; nextBefore?: string | null }> {
  const args: Record<string, unknown> = { botId: input.botId }
  if (input.channel) args.channel = input.channel
  if (input.q?.trim()) args.q = input.q.trim()
  if (input.before) args.before = input.before
  if (input.limit) args.limit = input.limit
  return client.call('platform.bot.conversation.list', args, opts)
}

export function getBotConversation(
  client: Caller,
  id: string,
  opts: CallOpts = {},
): Promise<{
  conversation: Omit<BotConversationItem, 'questions' | 'unanswered' | 'up' | 'down' | 'lastQuestion'> & {
    botId: string
  }
  messages: BotMessage[]
}> {
  return client.call('platform.bot.conversation.get', { id }, opts)
}

export function botFeedback(
  client: Caller,
  input: { botId: string; messageId: string; value: -1 | 0 | 1 },
  opts: CallOpts = {},
): Promise<{ messageId: string; value: number }> {
  return client.call('platform.bot.feedback', { ...input }, opts)
}

export function listBotGaps(
  client: Caller,
  input: { botId?: string; kbId?: string; status?: BotGapStatus },
  opts: CallOpts = {},
): Promise<{ items: BotGap[] }> {
  const args: Record<string, unknown> = {}
  if (input.botId) args.botId = input.botId
  if (input.kbId) args.kbId = input.kbId
  if (input.status) args.status = input.status
  return client.call('platform.bot.gap.list', args, opts)
}

export function convertBotGap(
  client: Caller,
  input: { id: string; kbId: string; title: string; text: string },
  opts: CallOpts = {},
): Promise<{ id: string; sourceId: string; compileId?: string }> {
  return client.call('platform.bot.gap.convert', { ...input }, opts)
}

export function ignoreBotGap(client: Caller, id: string, opts: CallOpts = {}): Promise<{ id: string; status: string }> {
  return client.call('platform.bot.gap.ignore', { id }, opts)
}

export function getBotStats(client: Caller, botId: string, days: 7 | 30, opts: CallOpts = {}): Promise<BotStats> {
  return client.call('platform.bot.stats', { botId, days }, opts)
}

/** 把没答上来的问题补进知识库时的草稿：标题取问题（最长 60 字），正文为问答格式，答案留给管理员填写。 */
export function botGapDraft(question: string): { title: string; text: string } {
  const q = question.trim()
  return { title: [...q].slice(0, 60).join(''), text: `问：${q}\n答：` }
}

/**
 * 网页试用（platform.bot.trial）：请求流式响应，逐段产出 delta，最后产出 result。
 * 服务端在流开始前出错时按普通 JSON 错误返回（抛 ApiError）；流中途的 error 事件同样抛出。
 */
export async function* botTrial(
  input: { botId: string; sessionId: string; text: string },
  opts: { baseUrl?: string; transport?: Transport; signal?: AbortSignal } = {},
): AsyncGenerator<BotTrialEvent> {
  const transport = opts.transport ?? defaultTransport
  const init: RequestInit = {
    method: 'POST',
    headers: { Accept: 'text/event-stream, application/json', 'Content-Type': 'application/json' },
    credentials: 'same-origin',
    cache: 'no-store',
    body: JSON.stringify(input),
  }
  if (opts.signal) init.signal = opts.signal
  const res = await streamCall(transport, `${opts.baseUrl ?? ''}/api/call/platform.bot.trial`, init)
  if (res.type === 'json') {
    const json = res.json
    if (!isRecord(json) || typeof json.text !== 'string') {
      throw errorFromResponse(500, { code: 'internal', message: '响应不是有效的回答' })
    }
    yield { type: 'result', result: json as unknown as BotTrialResult }
    return
  }
  if (!res.body) throw errorFromResponse(500, { code: 'internal', message: '响应不是有效的回答' })
  for await (const { event, data } of parseSse(decodeSseBody(res.body))) {
    const json = parseJsonText(data)
    if (event === 'delta' && isRecord(json) && typeof json.text === 'string') {
      yield { type: 'delta', text: json.text }
    } else if (event === 'result' && isRecord(json)) {
      yield { type: 'result', result: json as unknown as BotTrialResult }
    } else if (event === 'error') {
      throw errorFromResponse(500, json)
    }
  }
}
