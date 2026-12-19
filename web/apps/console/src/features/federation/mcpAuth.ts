// 自定义连接的添加向导与登录授权（第 23.5.6.1、23.5.7.3 节 D，ADR-377～380）：纯逻辑。
// 组件（AddMcpWizard、McpConnectionCard、useMcpAuthWindow）供 "我的 MCP 连接" 页与连接器页的 "自定义连接" 分组复用。

import { isUuid } from '@zeokeel/api-client'
import { brandIds } from '@zeokeel/brand'
import {
  type HeaderRow,
  headersObject,
  type McpTransport,
  type PersonalMcpServer,
  type PersonalMcpTool,
} from './myMcp.ts'

/** platform.federation.mine.connect 的结果。 */
export type ConnectResultKind = 'ready' | 'authorize' | 'need_client_id' | 'need_token' | 'unreachable'

export interface AuthFlow {
  flowId: string
  authorizeUrl: string
  expiresAt?: string
}

export interface ConnectResult extends Partial<AuthFlow> {
  result: ConnectResultKind
  tools?: PersonalMcpTool[]
  toolCount?: number
  error?: string
  /** 平台的回调地址（需要员工在对方后台登记应用时显示）。 */
  callbackUrl: string
}

/** platform.federation.mine.auth.status 的结果。 */
export interface AuthStatus {
  status: 'waiting' | 'done' | 'failed' | 'expired'
  connection?: PersonalMcpServer
  error?: string
}

export interface ConnectDraft {
  title: string
  url: string
  transport: McpTransport
  /** 访问令牌（服务不支持登录授权时填写）。 */
  token: string
  clientId: string
  clientSecret: string
  headers: HeaderRow[]
}

export function emptyConnectDraft(): ConnectDraft {
  return { title: '', url: '', transport: 'streamable', token: '', clientId: '', clientSecret: '', headers: [] }
}

/** 向导草稿 → mine.connect 参数（空的不带）。 */
export function connectArgs(d: ConnectDraft): Record<string, unknown> {
  const out: Record<string, unknown> = { title: d.title.trim(), url: d.url.trim(), transport: d.transport }
  if (d.clientId.trim()) out.clientId = d.clientId.trim()
  if (d.clientSecret.trim()) out.clientSecret = d.clientSecret.trim()
  if (d.token.trim()) out.token = d.token.trim()
  const h = headersObject(d.headers)
  if (h && Object.keys(h).length > 0) out.headers = h
  return out
}

/** 向导草稿 → mine.add 参数（直接可用或填了令牌时，完成时保存）。 */
export function addArgsFromConnect(d: ConnectDraft): Record<string, unknown> {
  const { clientId: _c, clientSecret: _s, ...rest } = connectArgs(d)
  return rest
}

export type WizardPhase = 'ready' | 'authorize' | 'needToken' | 'needClientId' | 'unreachable'

export function wizardPhase(r: ConnectResult): WizardPhase {
  switch (r.result) {
    case 'ready':
      return 'ready'
    case 'authorize':
      return 'authorize'
    case 'need_client_id':
      return 'needClientId'
    case 'need_token':
      return 'needToken'
    default:
      return 'unreachable'
  }
}

// ---- 授权窗口状态机 ----

export type AuthPhase = 'idle' | 'waiting' | 'blocked' | 'notDone' | 'done' | 'failed' | 'expired'

export interface AuthState {
  phase: AuthPhase
  flowId?: string
  authorizeUrl?: string
  connection?: PersonalMcpServer
  error?: string
}

export const initialAuth: AuthState = { phase: 'idle' }

export type AuthAction =
  | { type: 'opened'; flow: AuthFlow; popup: boolean }
  | { type: 'closed' }
  | { type: 'status'; status: AuthStatus }
  | { type: 'reset' }

const FINAL: readonly AuthPhase[] = ['done', 'failed', 'expired']

/** 授权窗口状态：打开（或被拦截）→ 等待 → 完成 / 失败 / 过期；窗口关了还没完成 → notDone。完成后的迟到事件忽略。 */
export function authReducer(s: AuthState, a: AuthAction): AuthState {
  if (a.type === 'reset') return initialAuth
  if (a.type === 'opened') {
    return { phase: a.popup ? 'waiting' : 'blocked', flowId: a.flow.flowId, authorizeUrl: a.flow.authorizeUrl }
  }
  if (FINAL.includes(s.phase)) return s
  if (a.type === 'closed') return s.phase === 'waiting' ? { ...s, phase: 'notDone' } : s
  switch (a.status.status) {
    case 'done':
      return { ...s, phase: 'done', ...(a.status.connection ? { connection: a.status.connection } : {}) }
    case 'failed':
      return { ...s, phase: 'failed', ...(a.status.error ? { error: a.status.error } : {}) }
    case 'expired':
      return { ...s, phase: 'expired' }
    default:
      return s
  }
}

/** 正在等待员工在对方页面授权（需要轮询）。 */
export const authPending = (p: AuthPhase) => p === 'waiting' || p === 'blocked' || p === 'notDone'

// ---- 回调页 ↔ 原页面 ----

export const AUTH_MESSAGE_TYPE = brandIds.storageKey('mcp-auth')

export interface AuthMessage {
  type: typeof AUTH_MESSAGE_TYPE
  status: 'done' | 'failed'
}

export function authMessage(status: AuthMessage['status']): AuthMessage {
  return { type: AUTH_MESSAGE_TYPE, status }
}

export function isAuthMessage(v: unknown): v is AuthMessage {
  return typeof v === 'object' && v !== null && (v as { type?: unknown }).type === AUTH_MESSAGE_TYPE
}

/** 回调地址参数：{state, code} 或 {state, error}；缺 state 时为 null。 */
export function callbackParams(search: string): { state: string; code?: string; error?: string } | null {
  const q = new URLSearchParams(search)
  const state = q.get('state')
  if (!state) return null
  const code = q.get('code')
  const error = q.get('error')
  if (error) return { state, error }
  if (!code) return { state, error: 'missing_code' }
  return { state, code }
}

/** /me/mcp-connections?reauthorize=<id>：助理提示授权过期后的直达。 */
export function reauthTarget(search: string): string | undefined {
  const id = new URLSearchParams(search).get('reauthorize') ?? ''
  return isUuid(id) ? id : undefined
}

/** 会话连接器菜单 "去查看" 的直达：?mcp=<id>（r7 遗留 3）。 */
export function viewTarget(search: string): string | undefined {
  const id = new URLSearchParams(search).get('mcp') ?? ''
  return isUuid(id) ? id : undefined
}

/** 连接器页里要滚动到并高亮的卡片：会话菜单 "去查看"（?mcp=），或助理提示的重新授权（?reauthorize=，仍需要时）。 */
export function cardHighlighted(s: Pick<PersonalMcpServer, 'id' | 'needsReauth'>, search: string): boolean {
  if (s.id === viewTarget(search)) return true
  return s.id === reauthTarget(search) && s.needsReauth === true
}

/** 授权窗口的特性：居中的小窗口。 */
export function popupFeatures(): string {
  const w = 520
  const h = 720
  if (typeof window === 'undefined') return `popup=yes,width=${w},height=${h}`
  const left = Math.max(0, Math.round(window.screenX + (window.outerWidth - w) / 2))
  const top = Math.max(0, Math.round(window.screenY + (window.outerHeight - h) / 2))
  return `popup=yes,width=${w},height=${h},left=${left},top=${top}`
}

/**
 * 回调页通知原页面（ADR-484）：有 opener 时 postMessage；另经同源 BroadcastChannel 广播——授权弹窗跳到对方站点后
 * 浏览器可能切断 opener 关系（对方页面的 COOP 等），只靠 opener 时原页面收不到。
 */
export function notifyAuthDone(status: AuthMessage['status'], opener: Window | null): void {
  const m = authMessage(status)
  try {
    if (opener && !opener.closed && typeof window !== 'undefined') opener.postMessage(m, window.location.origin)
  } catch {
    // 原页面已不在或跨源
  }
  try {
    const ch = new BroadcastChannel(AUTH_MESSAGE_TYPE)
    ch.postMessage(m)
    ch.close()
  } catch {
    // 不支持 BroadcastChannel：原页面靠轮询
  }
}

/** 原页面接收回调页的通知：本站同源的 postMessage 与 BroadcastChannel；返回取消订阅。 */
export function listenAuthMessages(cb: (m: AuthMessage) => void): () => void {
  const onMessage = (e: MessageEvent) => {
    if (e.origin === window.location.origin && isAuthMessage(e.data)) cb(e.data)
  }
  const hasWindow = typeof window !== 'undefined'
  if (hasWindow) window.addEventListener('message', onMessage)
  let ch: BroadcastChannel | undefined
  try {
    ch = new BroadcastChannel(AUTH_MESSAGE_TYPE)
    ch.onmessage = (e: MessageEvent) => {
      if (isAuthMessage(e.data)) cb(e.data)
    }
  } catch {
    ch = undefined
  }
  return () => {
    if (hasWindow) window.removeEventListener('message', onMessage)
    ch?.close()
  }
}
