// 确认页数据（platform.confirmation.view / decide，第 10.6.3 节、第 12.4 节）。
// 规格未给出输出结构；后端（internal/platform/confirmations.go）返回 title、app、args、inputSchema，
// 这里把它转换为确认页使用的结构（参数按输入 Schema 展开为 {name, title, value}）。
import { type BatchConfirmData, toBatchData } from './batchConfirmation.ts'
import type { ConfirmationOutcome, ErrorBody } from './errors.ts'

export type ConfirmationStatus = 'pending' | 'approved' | 'executed' | 'rejected' | 'expired' | 'failed'
export type ConfirmationRisk = 'low' | 'medium' | 'high' | 'critical'

export interface ConfirmationParam {
  name: string
  title: string
  value: unknown
  /** 输入 Schema 的说明（没有中文标题时确认卡可取其开头作标题，N1，ADR-373）。 */
  description?: string
}

/** 确认页使用的结构。 */
export interface ConfirmationView {
  id: string
  status: ConfirmationStatus
  capabilityId: string
  capabilityTitle: string
  appTitle?: string
  clientName: string
  risk: ConfirmationRisk
  /** Risk = critical 且会话 auth_time 不在重新认证窗口内（第 9.2.4 节）。 */
  reauthRequired: boolean
  /** 面向业务用户的参数（不含内部参数）。 */
  params: ConfirmationParam[]
  /** 内部参数（内容哈希、幂等键等，输入 Schema 中 x-zeokeel-internal: true）：确认页放在 "技术详情" 中。 */
  internalParams?: ConfirmationParam[]
  /** 原始预览（兼容）。 */
  preview?: unknown
  /** 预览的第一段：面向业务用户的摘要（第 12.4 节，ADR-040）。 */
  summary?: string
  /** 预览空行之后的部分：技术详情（迁移计划说明等），确认页折叠显示。 */
  details?: string
  expiresAt: string
  result?: unknown
  error?: ErrorBody
  /** 单项 / 批量确认（ADR-387）；旧后端没有该字段时为 single。 */
  kind?: 'single' | 'batch'
  /** 决定来源：平台 ui / 微信 wechat / 会话规则 rule（ADR-389）。 */
  decidedVia?: 'ui' | 'wechat' | 'rule'
  /** 批量确认详情（kind = batch）。 */
  batch?: BatchConfirmData
}

/** 确认页使用的数据（ConfirmationView 的别名）。 */
export type ConfirmationViewData = ConfirmationView

/** 距 expiresAt 的剩余秒数（向下取整，不小于 0；非法时间按已过期）。 */
export function remainingSeconds(expiresAt: string, now: Date): number {
  const t = Date.parse(expiresAt)
  if (Number.isNaN(t)) return 0
  return Math.max(0, Math.floor((t - now.getTime()) / 1000))
}

/** 格式化为 mm:ss；一小时以上为 h:mm:ss（助理的确认可等待 8 小时，"476:33" 难以读懂）。 */
export function formatRemaining(seconds: number): string {
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  const s = seconds % 60
  const ss = String(s).padStart(2, '0')
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${ss}` : `${String(m).padStart(2, '0')}:${ss}`
}

/** 把确认的最终状态转换为 ConfirmationOutcome；未到最终状态时为 undefined。 */
export function outcomeOf(v: ConfirmationView): ConfirmationOutcome | undefined {
  switch (v.status) {
    case 'executed':
      return { status: 'executed', result: v.result }
    case 'rejected':
    case 'expired':
    case 'failed':
      return v.error ? { status: v.status, error: v.error } : { status: v.status }
    default:
      return undefined
  }
}

/** platform.confirmation.view 的原始输出（后端 outSchema）。 */
export interface ConfirmationViewOutput {
  id: string
  status: ConfirmationStatus | (string & {})
  capabilityId: string
  title?: string
  app?: string
  clientId?: string
  clientName?: string
  risk: ConfirmationRisk | (string & {})
  args?: Record<string, unknown>
  inputSchema?: unknown
  preview?: unknown
  createdAt?: string
  expiresAt: string
  requiresReauth?: boolean
  reauthRequired?: boolean
  result?: unknown
  error?: ErrorBody
  kind?: string
  decidedVia?: string
  batch?: unknown
  /** 兼容：已是确认页结构时的字段。 */
  capabilityTitle?: string
  appTitle?: string
  params?: ConfirmationParam[]
}

/** platform.confirmation.decide 的输出。 */
export interface ConfirmationDecideOutput {
  id: string
  status: ConfirmationStatus | (string & {})
  result?: unknown
  error?: ErrorBody
}

type Props = Record<string, { title?: unknown; description?: unknown; 'x-zeokeel-internal'?: unknown } | undefined>

function schemaProps(schema: unknown): Props {
  if (!schema || typeof schema !== 'object') return {}
  const p = (schema as { properties?: unknown }).properties
  return p && typeof p === 'object' ? (p as Props) : {}
}

/** 没有输入 Schema 标记时，按名称识别的内部参数（哈希、幂等键、行版本）。 */
const INTERNAL_NAMES = /^(contentHash|ifContentHash|baseContentHash|candidateHash|idempotency_?key|row_?version)$/i

function paramsOf(args: Record<string, unknown> | undefined, schema: unknown): ConfirmationParam[] {
  if (!args) return []
  const props = schemaProps(schema)
  const names = [...Object.keys(props).filter((k) => k in args), ...Object.keys(args).filter((k) => !(k in props))]
  return names.map((name) => {
    const title = props[name]?.title
    const description = props[name]?.description
    const p: ConfirmationParam = { name, title: typeof title === 'string' && title ? title : name, value: args[name] }
    if (typeof description === 'string' && description !== '') p.description = description
    return p
  })
}

function isInternal(name: string, schema: unknown): boolean {
  return schemaProps(schema)[name]?.['x-zeokeel-internal'] === true || INTERNAL_NAMES.test(name)
}

/**
 * 预览按第一个空行分为摘要与技术详情（第 12.4 节，ADR-040）：第一段是面向业务用户的一句话，其余（迁移计划说明等）折叠显示。
 * 非字符串预览整体作为技术详情。
 */
export function splitPreview(preview: unknown): { summary?: string; details?: string } {
  if (preview === undefined || preview === null || preview === '') return {}
  if (typeof preview !== 'string') return { details: JSON.stringify(preview, null, 2) }
  const text = preview.replace(/\r\n/g, '\n').trim()
  const i = text.indexOf('\n\n')
  if (i < 0) return { summary: text }
  const details = text.slice(i + 2).trim()
  return details ? { summary: text.slice(0, i).trim(), details } : { summary: text.slice(0, i).trim() }
}

/** 后端确认详情 → 确认页结构。 */
export function toConfirmationView(raw: ConfirmationViewOutput): ConfirmationView {
  const v: ConfirmationView = {
    id: raw.id,
    status: raw.status as ConfirmationStatus,
    capabilityId: raw.capabilityId,
    capabilityTitle: raw.capabilityTitle ?? raw.title ?? raw.capabilityId,
    clientName: raw.clientName ?? raw.clientId ?? '',
    risk: raw.risk as ConfirmationRisk,
    reauthRequired: raw.reauthRequired === true,
    params: [],
    expiresAt: raw.expiresAt,
  }
  const all = Array.isArray(raw.params) ? raw.params : paramsOf(raw.args, raw.inputSchema)
  const internal = all.filter((p) => isInternal(p.name, raw.inputSchema))
  v.params = all.filter((p) => !isInternal(p.name, raw.inputSchema))
  if (internal.length > 0) v.internalParams = internal
  const app = raw.appTitle ?? raw.app
  if (app) v.appTitle = app
  if (raw.preview !== undefined && raw.preview !== null && raw.preview !== '') {
    v.preview = raw.preview
    Object.assign(v, splitPreview(raw.preview))
  }
  if (raw.result !== undefined) v.result = raw.result
  if (raw.error !== undefined) v.error = raw.error
  v.kind = raw.kind === 'batch' ? 'batch' : 'single'
  if (raw.decidedVia === 'ui' || raw.decidedVia === 'wechat' || raw.decidedVia === 'rule') v.decidedVia = raw.decidedVia
  const batch = v.kind === 'batch' ? toBatchData(raw.batch) : undefined
  if (batch) v.batch = batch
  return v
}

/** decide 只返回状态与结果：合并到已加载的详情。 */
export function mergeDecision(prev: ConfirmationView, out: ConfirmationDecideOutput): ConfirmationView {
  const v: ConfirmationView = { ...prev, status: out.status as ConfirmationStatus }
  if (out.result !== undefined) v.result = out.result
  if (out.error !== undefined) v.error = out.error
  return v
}
