// 第三方 MCP 联邦与 OpenAPI 转能力（platform.federation.*，第 10.14.6 节；后端 internal/federation）。

export type FederationKind = 'mcp' | 'openapi'

/** 服务的认证方式（第 10.14.4 节）。apikey：per = server 时由管理员给出共用密钥，per = user 时每个用户 set_api_key。 */
export type FederationAuth =
  | { type: 'none' }
  | { type: 'oauth2'; authorizationEndpoint: string; tokenEndpoint: string; clientId: string; scopes?: string[] }
  | { type: 'apikey'; in: 'header' | 'query' | 'cookie'; name: string; scheme?: string; per: 'server' | 'user' }

export interface FederationServer {
  id: string
  prefix: string
  kind: FederationKind
  title: string
  url: string
  baseUrl?: string
  authType?: 'none' | 'oauth2' | 'apikey' | (string & {})
  auth?: FederationAuth
  /** per = server 的 API key 是否已设置（密钥本身不返回）。 */
  apiKeySet?: boolean
  status: 'active' | 'disabled' | (string & {})
  syncedAt?: string | null
  syncError?: string | null
  toolCounts?: Partial<Record<'pending' | 'enabled' | 'disabled' | 'changed' | 'unsupported', number>>
}

/** 工具定义（后端 federation.ToolDef）。 */
export interface FederationToolDef {
  name: string
  title?: string
  description: string
  inputSchema: unknown
  annotations?: Record<string, boolean>
  http?: {
    method: string
    path: string
    params?: Array<{ name: string; in: string; required?: boolean }>
    body?: boolean
    base?: string
  }
}

export interface FederationTool {
  name: string
  toolKey: string
  capabilityId: string
  status: 'pending' | 'enabled' | 'disabled' | (string & {})
  changed?: boolean
  removed?: boolean
  unsupportedReason?: string
  kind?: string
  risk?: string
  approvedDef?: FederationToolDef | null
  currentDef?: FederationToolDef
  approvedAt?: string | null
}

/** platform.federation.list 的输出。 */
export interface FederationListOutput {
  servers: FederationServer[]
}

/** platform.federation.get 的输出：服务与其工具。 */
export interface FederationServerDetail {
  server: FederationServer
  tools: FederationTool[]
}

export interface FederationRegisterInput {
  prefix: string
  kind: FederationKind
  title: string
  url: string
  baseUrl?: string
  auth?: FederationAuth
  /** oauth2 的客户端密钥（只写）。 */
  clientSecret?: string
  /** apikey 且 per = server 时服务共用的密钥（只写）。 */
  apiKey?: string
}

/** platform.federation.update 的输入：省略的键不修改；prefix、kind 不可修改。 */
export type FederationUpdateInput = { id: string } & Partial<Omit<FederationRegisterInput, 'prefix' | 'kind'>>

export interface FederationUpdateOutput {
  id: string
  /** 修改了地址或认证方式：全部工具回到待批准状态。 */
  resetApprovals: boolean
}

/** platform.federation.tool.approve / disable 的输出：状态有变化的工具名。 */
export interface FederationToolsOutput {
  updated: string[]
}

export interface FederationSyncOutput {
  added: number
  changed: number
  removed: number
  unchanged: number
  unsupported: number
}

/** platform.federation.connections 的一项（本人，第 10.14.6 节）。 */
export interface FederationConnection {
  id: string
  prefix: string
  title: string
  authType: string
  /** apikey 服务的密钥归属：server 为管理员配置的共用密钥（本人无需操作），user 为每人 set_api_key；其他类型为 null。 */
  per?: 'server' | 'user' | null
  connected: boolean
  connectedAt?: string | null
  /** OAuth 授权已过期且无法自动续期（需要重新授权，第 10.14.4 节）；旧后端没有该字段。 */
  expired?: boolean
}

export interface FederationConnectionsOutput {
  servers: FederationConnection[]
}

/** platform.federation.connect 的输出：浏览器跳转到 authorizeUrl，10 分钟内完成。 */
export interface FederationConnectOutput {
  authorizeUrl: string
  expiresAt: string
}

/** platform.federation.connect_finish 的输出。 */
export interface FederationConnectFinishOutput {
  connected: boolean
  id: string
  prefix: string
}
