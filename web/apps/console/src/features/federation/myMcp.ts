// 我的 MCP 连接（第 10.14.10 节，ADR-339～342）：表单与状态的纯逻辑。

export type McpTransport = 'streamable' | 'sse' | 'stdio'

/** 在员工电脑环境里运行的连接（第 23.5.8 节，ADR-413～416）。 */
export type StdioKind = 'npm' | 'uv' | 'python' | 'node' | 'command'
export type StdioInstallState = 'installing' | 'ready' | 'failed'

export interface StdioInfo {
  kind: StdioKind
  /** 员工写的启动命令（重新拼成的一行）。 */
  commandLine: string
  package?: string
  /** 环境变量名称（值加密保存、不回显）。 */
  envNames: string[]
  installState: StdioInstallState
  installedAt?: string | null
  lastStartedAt?: string | null
  running: boolean
  lastExit?: string | null
  lastExitAt?: string | null
  installDir: string
  offline: string[]
  timeoutSec: number
  needsInstall: boolean
}

export interface PersonalMcpTool {
  name: string
  title?: string
  description?: string
  readOnly: boolean
}

export interface PersonalMcpServer {
  id: string
  title: string
  url: string
  transport: McpTransport
  enabled: boolean
  sessionEnabled?: boolean
  authSet: boolean
  headerNames: string[]
  toolPrefix: string
  toolCount: number
  tools: PersonalMcpTool[]
  toolsAt?: string | null
  lastError?: string | null
  createdAt: string
  updatedAt: string
  /** static：无凭据 / 访问令牌 / 请求头；oauth：登录授权（ADR-377）。旧数据可能缺省。 */
  authKind?: 'static' | 'oauth'
  /** 登录授权已过期，需要重新授权（ADR-380）。 */
  needsReauth?: boolean
  /** 在电脑环境里运行的连接的状态；其他连接为空。 */
  stdio?: StdioInfo | null
}

/** 内置推荐连接：厂商官方托管的 MCP 服务，一键连接、各自授权（ADR-497）。 */
export interface McpPreset {
  key: string
  title: string
  url: string
  description: string
}

export interface PersonalMcpList {
  allowed: boolean
  max: number
  servers: PersonalMcpServer[]
  presets?: McpPreset[]
}

function sameMcpUrl(a: string, b: string): boolean {
  const norm = (u: string) => u.trim().replace(/\/+$/, '').toLowerCase()
  return norm(a) === norm(b)
}

/** 还没有连上的推荐连接（已有同地址的连接就不再推荐）。 */
export function pendingPresets(list: PersonalMcpList): McpPreset[] {
  return (list.presets ?? []).filter((p) => !list.servers.some((s) => sameMcpUrl(s.url, p.url)))
}

export interface PersonalMcpTestResult {
  ok: boolean
  toolCount: number
  tools: PersonalMcpTool[]
  error?: string
  tookMs?: number
}

export interface PersonalMcpAdmin {
  allowed: boolean
  servers: number
  users: number
  enabledServers: number
}

export interface HeaderRow {
  name: string
  value: string
}

export interface McpDraft {
  title: string
  url: string
  transport: McpTransport
  /** 新令牌；编辑时留空表示不修改。 */
  token: string
  clearToken: boolean
  headers: HeaderRow[]
  /** 编辑时是否重新设置了请求头（重新设置会整体替换）。 */
  headersTouched: boolean
}

export const MY_MCP_KEY = ['platform.federation.mine.list'] as const

export function emptyDraft(): McpDraft {
  return {
    title: '',
    url: '',
    transport: 'streamable',
    token: '',
    clearToken: false,
    headers: [],
    headersTouched: true,
  }
}

export function draftFromServer(s: PersonalMcpServer): McpDraft {
  return {
    title: s.title,
    url: s.url,
    transport: s.transport,
    token: '',
    clearToken: false,
    headers: [],
    headersTouched: false,
  }
}

const HEADER_NAME = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/

/** 键值行 → 请求头对象；空行忽略；名称非法、有值无名或重复（不区分大小写）时返回 null。 */
export function headersObject(rows: readonly HeaderRow[]): Record<string, string> | null {
  const out: Record<string, string> = {}
  const seen = new Set<string>()
  for (const r of rows) {
    const name = r.name.trim()
    if (!name && !r.value.trim()) continue
    if (!name || !HEADER_NAME.test(name) || seen.has(name.toLowerCase())) return null
    seen.add(name.toLowerCase())
    out[name] = r.value
  }
  return out
}

export function validUrl(u: string): boolean {
  return /^https?:\/\/[^\s/]+/i.test(u.trim())
}

/** 表单错误（i18n 键）。 */
export function draftErrors(d: McpDraft): Partial<Record<'title' | 'url' | 'headers', string>> {
  const e: Partial<Record<'title' | 'url' | 'headers', string>> = {}
  if (!d.title.trim()) e.title = 'myMcp.err.title'
  if (!d.url.trim()) e.url = 'myMcp.err.url'
  else if (!validUrl(d.url)) e.url = 'myMcp.err.urlFormat'
  if (d.headersTouched && headersObject(d.headers) === null) e.headers = 'myMcp.err.headers'
  return e
}

export function addArgs(d: McpDraft): Record<string, unknown> {
  const out: Record<string, unknown> = { title: d.title.trim(), url: d.url.trim(), transport: d.transport }
  if (d.token.trim()) out.token = d.token.trim()
  const h = headersObject(d.headers)
  if (h && Object.keys(h).length > 0) out.headers = h
  return out
}

export function updateArgs(d: McpDraft, s: PersonalMcpServer): Record<string, unknown> {
  const out: Record<string, unknown> = { id: s.id }
  if (d.title.trim() !== s.title) out.title = d.title.trim()
  if (d.url.trim() !== s.url) out.url = d.url.trim()
  if (d.transport !== s.transport) out.transport = d.transport
  if (d.token.trim()) out.token = d.token.trim()
  else if (d.clearToken) out.clearToken = true
  if (d.headersTouched) out.headers = headersObject(d.headers) ?? {}
  return out
}

export function testArgs(d: McpDraft, s?: PersonalMcpServer): Record<string, unknown> {
  const out: Record<string, unknown> = { ...(s ? { id: s.id } : {}), url: d.url.trim(), transport: d.transport }
  if (d.token.trim()) out.token = d.token.trim()
  if (d.headersTouched) {
    const h = headersObject(d.headers)
    if (h && (Object.keys(h).length > 0 || s)) out.headers = h
  }
  return out
}

export type ServerStatus = 'adminOff' | 'off' | 'installing' | 'reauth' | 'error' | 'empty' | 'ok'

export function serverStatus(s: PersonalMcpServer, allowed: boolean): ServerStatus {
  if (!allowed) return 'adminOff'
  if (!s.enabled) return 'off'
  if (s.stdio?.installState === 'installing') return 'installing'
  if (s.needsReauth) return 'reauth'
  if (s.lastError) return 'error'
  if (s.toolCount === 0) return 'empty'
  return 'ok'
}
