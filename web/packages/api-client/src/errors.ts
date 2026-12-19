import { asString, isRecord } from './json.ts'

/** 统一错误码（规格第 10.5.1 节）。 */
export type ErrorCode =
  | 'invalid_input'
  | 'unauthenticated'
  | 'insufficient_scope'
  | 'forbidden'
  | 'confirmation_unavailable'
  | 'not_found'
  | 'conflict'
  | 'confirmation_required'
  | 'confirmation_pending'
  | 'validation_failed'
  | 'rule_violated'
  | 'record_locked'
  | 'rate_limited'
  | 'unavailable'
  | 'internal'

const CODES: ReadonlySet<string> = new Set<ErrorCode>([
  'invalid_input',
  'unauthenticated',
  'insufficient_scope',
  'forbidden',
  'confirmation_unavailable',
  'not_found',
  'conflict',
  'confirmation_required',
  'confirmation_pending',
  'validation_failed',
  'rule_violated',
  'record_locked',
  'rate_limited',
  'unavailable',
  'internal',
])

export interface FieldError {
  field: string
  reason: string
  message: string
}

/** 统一错误结构。 */
export interface ErrorBody {
  code: ErrorCode
  message: string
  fieldErrors?: FieldError[]
  hint?: string
  retryable: boolean
  retryAfterMs?: number
  traceId?: string
  /** 附加信息（例如 reason = capability_not_found，ADR-041）。 */
  details?: Record<string, unknown>
  /** 请求 ID（响应头 X-Request-Id，不在响应体中）；用于向管理员报告问题。 */
  requestId?: string
}

/** 确认指引（HTTP 428，第 10.6.3 节）。 */
export interface ConfirmationGuide {
  confirmationId: string
  confirmUrl: string
  expiresAt: string
}

/** 后端返回的错误（或网络错误，status 为 0）。 */
export class ApiError extends Error {
  readonly status: number
  readonly body: ErrorBody

  constructor(status: number, body: ErrorBody) {
    super(body.message)
    this.name = 'ApiError'
    this.status = status
    this.body = body
  }

  get code(): ErrorCode {
    return this.body.code
  }
  get fieldErrors(): FieldError[] {
    return this.body.fieldErrors ?? []
  }
  get hint(): string | undefined {
    return this.body.hint
  }
  get retryable(): boolean {
    return this.body.retryable
  }
  get retryAfterMs(): number | undefined {
    return this.body.retryAfterMs
  }
  get traceId(): string | undefined {
    return this.body.traceId
  }
  get details(): Record<string, unknown> | undefined {
    return this.body.details
  }
  get requestId(): string | undefined {
    return this.body.requestId
  }
}

/** 调用需要人工确认（428）。 */
export class ConfirmationRequiredError extends ApiError {
  readonly confirmation: ConfirmationGuide

  constructor(status: number, body: ErrorBody, confirmation: ConfirmationGuide) {
    super(status, body)
    this.name = 'ConfirmationRequiredError'
    this.confirmation = confirmation
  }
}

/** 确认对话框的结果。 */
export type ConfirmationOutcome =
  | { status: 'executed'; result: unknown }
  | { status: 'rejected' | 'expired' | 'failed' | 'cancelled'; error?: ErrorBody }

/** 用户没有确认执行，或执行失败。 */
export class ConfirmationNotExecutedError extends Error {
  readonly confirmation: ConfirmationGuide
  readonly outcome: Exclude<ConfirmationOutcome, { status: 'executed' }>

  constructor(confirmation: ConfirmationGuide, outcome: Exclude<ConfirmationOutcome, { status: 'executed' }>) {
    super(outcome.error?.message ?? `确认未执行：${outcome.status}`)
    this.name = 'ConfirmationNotExecutedError'
    this.confirmation = confirmation
    this.outcome = outcome
  }
}

function codeForStatus(status: number): ErrorCode {
  switch (status) {
    case 400:
      return 'invalid_input'
    case 401:
      return 'unauthenticated'
    case 403:
      return 'forbidden'
    case 404:
      return 'not_found'
    case 409:
      return 'conflict'
    case 422:
      return 'validation_failed'
    case 428:
      return 'confirmation_required'
    case 429:
      return 'rate_limited'
    case 502:
    case 503:
    case 504:
      return 'unavailable'
    default:
      return 'internal'
  }
}

function parseFieldErrors(v: unknown): FieldError[] | undefined {
  if (!Array.isArray(v)) return undefined
  return v.filter(isRecord).map((e) => ({
    field: asString(e.field) ?? '',
    reason: asString(e.reason) ?? '',
    message: asString(e.message) ?? '',
  }))
}

/** errorFromResponse 把响应体解析为 ApiError；不符合错误结构的字段不采用。requestId 取自响应头 X-Request-Id。 */
export function errorFromResponse(status: number, json: unknown, requestId?: string | null): ApiError {
  const fallback = codeForStatus(status)
  const o = isRecord(json) ? json : {}
  const rawCode = asString(o.code)
  const code = rawCode && CODES.has(rawCode) ? (rawCode as ErrorCode) : fallback
  const body: ErrorBody = {
    code,
    message: asString(o.message) ?? `请求失败（HTTP ${status}）`,
    retryable: typeof o.retryable === 'boolean' ? o.retryable : code === 'unavailable' || code === 'rate_limited',
  }
  const fe = parseFieldErrors(o.fieldErrors)
  if (fe) body.fieldErrors = fe
  const hint = asString(o.hint)
  if (hint) body.hint = hint
  if (typeof o.retryAfterMs === 'number') body.retryAfterMs = o.retryAfterMs
  const traceId = asString(o.traceId)
  if (traceId) body.traceId = traceId
  if (isRecord(o.details)) body.details = o.details
  if (requestId) body.requestId = requestId
  if (status === 428 && (code === 'confirmation_required' || code === 'confirmation_pending')) {
    const confirmationId = asString(o.confirmationId)
    const confirmUrl = asString(o.confirmUrl)
    const expiresAt = asString(o.expiresAt)
    if (confirmationId && confirmUrl && expiresAt) {
      return new ConfirmationRequiredError(status, body, { confirmationId, confirmUrl, expiresAt })
    }
  }
  return new ApiError(status, body)
}

/** isApiErrorCode：e 是否为指定错误码之一的 ApiError（网络错误与非 ApiError 均为 false）。 */
export function isApiErrorCode(e: unknown, ...codes: string[]): boolean {
  return e instanceof ApiError && codes.includes(e.code)
}

/** 能力不存在的 details.reason（registry 第 ① 步，ADR-041）。 */
export const REASON_CAPABILITY_NOT_FOUND = 'capability_not_found'

/** 能力不存在时 details 中的应用加载失败原因（字符串，ADR-467）：应用定义加载失败导致其能力未注册。 */
export const DETAIL_APP_LOAD_ERROR = 'appLoadError'

/**
 * 错误的显示方式（第 12.10.6 节、ADR-041）：
 * - defect：平台缺陷（internal、能力不存在、不可重试的 unavailable），界面统一显示 "平台内部错误，已记录，编号 ref"，
 *   不显示原始消息（可能含能力 ID 等内部细节），不提供重试；
 *   能力不存在且 details.appLoadError 有值时带 cause（应用加载失败原因），界面放在折叠的技术详情里（ADR-467）；
 * - 否则显示 message（及 hint），retryable 为 true 时才提供 "重试"。
 */
export type ErrorView =
  | { defect: true; retryable: false; ref?: string; cause?: string }
  | { defect: false; retryable: boolean; message?: string; hint?: string }

/** describeError 把任意错误归类为 ErrorView；所有错误显示（ErrorState、操作失败提示）都经过它。 */
export function describeError(e: unknown): ErrorView {
  if (e instanceof ApiError) {
    const defect =
      e.code === 'internal' ||
      (e.code === 'not_found' && e.details?.reason === REASON_CAPABILITY_NOT_FOUND) ||
      (e.code === 'unavailable' && !e.retryable)
    if (defect) {
      const v: ErrorView = { defect: true, retryable: false }
      const ref = e.traceId ?? e.requestId
      if (ref) v.ref = ref
      const cause =
        e.details?.reason === REASON_CAPABILITY_NOT_FOUND ? asString(e.details[DETAIL_APP_LOAD_ERROR]) : undefined
      if (cause) v.cause = cause
      return v
    }
    const v: ErrorView = { defect: false, retryable: e.retryable, message: e.message }
    if (e.hint) v.hint = e.hint
    return v
  }
  // 非 ApiError（网络层以外的前端异常、取消确认等）：无法判断能否重试，保持可重试
  if (e instanceof Error) return { defect: false, retryable: true, message: e.message }
  if (typeof e === 'string' && e !== '') return { defect: false, retryable: true, message: e }
  return { defect: false, retryable: true }
}

/**
 * isTransientError：加载失败后再试一次可能成功——网络不可达（status 0）、5xx（含平台缺陷，可能是瞬时故障）、
 * 429 限流；其余 4xx（无权限、不存在、参数错误等）结果不会变（ADR-130）。非 ApiError 的前端异常保持可重试。
 */
export function isTransientError(e: unknown): boolean {
  if (!(e instanceof ApiError)) return true
  return e.status === 0 || e.status >= 500 || e.status === 429
}

/** 查询失败后的自动重试次数上限（react-query 默认 3 次，4xx 也重试，页面要等约 7 秒才出错误）。 */
const QUERY_RETRY_LIMIT = 2

/**
 * shouldRetryQuery 是各前端 QueryClient 的 retry 判定（ADR-130）：只对网络错误与 5xx 自动重试，最多 2 次；
 * 4xx（401/403/404/422 等）、429 与前端异常立即失败，直接显示错误态。
 */
export function shouldRetryQuery(failureCount: number, e: unknown): boolean {
  if (failureCount >= QUERY_RETRY_LIMIT || !(e instanceof ApiError)) return false
  return e.status === 0 || e.status >= 500
}
