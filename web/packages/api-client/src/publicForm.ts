// 公开表单的匿名接口（规格第 11.11 节，ADR-086）：不带会话 Cookie、不带 ZeoKeel-Env，供 /p/* 页面使用。
import { ApiError, errorFromResponse } from './errors.ts'
import { defaultTransport, type Transport } from './transport.ts'
import { trimTrailingSlashes } from './url.ts'

/** 应用品牌（Application.spec.branding）。 */
export interface PublicBrand {
  title: string
  logo?: string
  primaryColor?: string
  footer?: string
}

/** GET /api/public/forms/<app>/<form> 的结果。 */
export interface PublicFormInfo {
  app: string
  form: string
  title: string
  intro?: string
  brand: PublicBrand
  submitLabel?: string
  schema: Record<string, unknown>
  uischema?: unknown
  identity: { mode: 'none' | 'email' | ''; emailField?: string }
  antiSpam: { honeypot: boolean; minSeconds: number; proofOfWork: number }
  status: boolean
  open: boolean
  formToken?: string
  challenge?: string
  expiresAt?: string
}

export interface PublicSubmitInput {
  formToken: string
  nonce?: string
  values?: Record<string, unknown>
  website?: string
  code?: string
  codeToken?: string
}

export interface PublicSubmitResult {
  recordId?: string
  message: string
  statusToken?: string
  statusUrl?: string
}

export interface PublicUploadInput {
  formToken: string
  field: string
  name: string
  size: number
  mime: string
}

export interface PublicUploadResult {
  fileId: string
  uploadUrl: string
  uploadToken: string
  /** 提交时作为字段值的签名引用。 */
  ref: string
}

export interface PublicStatusField {
  name: string
  title: string
  type?: string
  value: unknown
  display: string
}

export interface PublicStatus {
  title: string
  brand: PublicBrand
  submittedAt?: string
  updatedAt?: string
  fields: PublicStatusField[]
}

export interface PublicApi {
  form(app: string, form: string, signal?: AbortSignal): Promise<PublicFormInfo>
  code(
    app: string,
    form: string,
    input: { formToken: string; email: string },
  ): Promise<{ codeToken: string; expiresAt: string }>
  upload(app: string, form: string, input: PublicUploadInput): Promise<PublicUploadResult>
  /** 上传文件内容到 uploadUrl（第 13.1.3 节第 2 步）。 */
  put(uploadUrl: string, token: string, body: Blob, signal?: AbortSignal): Promise<void>
  submit(app: string, form: string, input: PublicSubmitInput): Promise<PublicSubmitResult>
  status(token: string, signal?: AbortSignal): Promise<PublicStatus>
}

const enc = encodeURIComponent

export function createPublicApi(opts: { baseUrl?: string; transport?: Transport } = {}): PublicApi {
  const base = trimTrailingSlashes(opts.baseUrl ?? '')
  const transport = opts.transport ?? defaultTransport

  async function send(url: string, init: RequestInit): Promise<unknown> {
    let res: Response
    try {
      res = await transport(url, { ...init, credentials: 'omit', cache: 'no-store' })
    } catch (e) {
      if (e instanceof DOMException && e.name === 'AbortError') throw e
      throw new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true })
    }
    const text = res.status === 204 ? '' : await res.text()
    let json: unknown
    try {
      json = text === '' ? undefined : JSON.parse(text)
    } catch {
      json = undefined
    }
    if (!res.ok) throw errorFromResponse(res.status, json, res.headers.get('X-Request-Id'))
    return json
  }
  const get = <T>(path: string, signal?: AbortSignal) =>
    send(base + path, {
      method: 'GET',
      headers: { Accept: 'application/json' },
      ...(signal ? { signal } : {}),
    }) as Promise<T>
  const post = <T>(path: string, body: unknown) =>
    send(base + path, {
      method: 'POST',
      headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }) as Promise<T>
  const formPath = (app: string, form: string) => `/api/public/forms/${enc(app)}/${enc(form)}`

  return {
    form: (app, form, signal) => get(formPath(app, form), signal),
    code: (app, form, input) => post(`${formPath(app, form)}/code`, input),
    upload: (app, form, input) => post(`${formPath(app, form)}/upload`, input),
    async put(uploadUrl, token, body, signal) {
      const url = /^https?:\/\//i.test(uploadUrl) ? uploadUrl : base + uploadUrl
      await send(url, {
        method: 'PUT',
        headers: { Authorization: `Upload ${token}`, 'Content-Type': body.type || 'application/octet-stream' },
        body,
        ...(signal ? { signal } : {}),
      })
    },
    submit: (app, form, input) => post(formPath(app, form), input),
    status: (token, signal) => get(`/api/public/status/${enc(token)}`, signal),
  }
}

// ---- <app>.inbound.list / <app>.inbound.logs（第 10.4.2 节，ADR-081）----

export type InboundKind = 'inbound' | 'public_form'
export type InboundOutcome = 'accepted' | 'ignored' | 'duplicate' | 'rejected' | 'failed'

export interface InboundItem {
  kind: InboundKind
  name: string
  title?: string
  enabled: boolean
  mode: 'call' | 'emit' | 'form'
  accept?: string
  auth?: 'hmac' | 'token'
  secretRef?: string
  capability?: string
  object?: string
  url: string
  testUrl?: string
  ok24h: number
  failed24h: number
  lastAt: string | null
}

export interface InboundListOutput {
  items: InboundItem[]
}

export interface InboundLogItem {
  id: string
  kind: InboundKind
  name: string
  at: string
  status: number
  outcome: InboundOutcome
  remoteIp: string | null
  eventId: string | null
  recordId: string | null
  error: string | null
  durationMs: number
}

export interface InboundLogsInput {
  kind?: InboundKind
  name?: string
  outcome?: InboundOutcome
  since?: string
  before?: string
  limit?: number
}

export interface InboundLogsOutput {
  items: InboundLogItem[]
  nextBefore?: string
}
