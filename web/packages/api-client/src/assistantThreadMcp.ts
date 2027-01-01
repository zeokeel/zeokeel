// 我的 MCP 连接在对话中的步骤（第 10.14.10 节，ADR-341）：tool_started / tool_result.mcp → 步骤行显示 "<连接> · <工具>"，
// 失败时展开可看原因。界面不显示 mcp__… 内部工具名。

export interface ThreadMcpInfo {
  /** 连接名（员工自己起的名字）。 */
  connection: string
  /** 外部工具名与标题。 */
  tool?: string
  toolTitle?: string
  /** 失败原因（业务化）。 */
  error?: string
}

const isRec = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const s = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' ? v.trim() : undefined)

export function parseThreadMcp(raw: unknown): ThreadMcpInfo | undefined {
  if (!isRec(raw)) return undefined
  const connection = s(raw.connection)
  if (!connection) return undefined
  const out: ThreadMcpInfo = { connection }
  const tool = s(raw.tool)
  if (tool) out.tool = tool
  const title = s(raw.toolTitle)
  if (title) out.toolTitle = title
  const error = s(raw.error)
  if (error) out.error = error
  return out
}

/** 是个人 MCP 工具（直接工具 mcp__… 或目录工具）。 */
export function isMcpTool(capabilityId: string | undefined): boolean {
  const id = capabilityId ?? ''
  return id.startsWith('mcp__') || id === 'mcp_tool_call' || id === 'mcp_tool_describe'
}

/** 连接授权过期、需要员工重新授权（tool_result.reauth，ADR-380）。通用对话卡片由连接器包（r7cli）渲染。 */
export interface ThreadReauthInfo {
  /** 连接类型：mcp（自定义连接）；连接器包可扩展其他类型。 */
  kind: string
  connectionId: string
  /** 连接名（员工自己起的名字）。 */
  connection: string
  /** 站内重新授权地址；只接受 /me/ 下的站内地址。 */
  url?: string
}

/** 只接受站内的授权地址（/me/connections… 或 /me/mcp-connections…），防止注入任意链接。 */
export function safeConnectUrl(raw: unknown): string | undefined {
  const u = s(raw)
  return u && /^\/me\/(mcp-)?connections(\?[\w=&%-]*)?$/.test(u) ? u : undefined
}

export function parseThreadReauth(raw: unknown): ThreadReauthInfo | undefined {
  if (!isRec(raw)) return undefined
  const kind = s(raw.kind)
  const connectionId = s(raw.connectionId)
  const connection = s(raw.connection)
  if (!kind || !connectionId || !connection) return undefined
  const out: ThreadReauthInfo = { kind, connectionId, connection }
  const url = safeConnectUrl(raw.url)
  if (url) out.url = url
  return out
}

/** 连接器调用的步骤信息（tool_result.connector，ADR-401～404）。 */
export interface ThreadConnectorInfo {
  name: string
  title: string
  /** available / not_connected / expired / error / not_enabled（公司没开通）/ off（你关掉了）。 */
  status: 'available' | 'not_connected' | 'expired' | 'error' | 'not_enabled' | 'off'
  /** 命令类别：read / self_write / outbound / blocked。 */
  kind?: string
  /** 业务化动作（"查看日程"）。 */
  action?: string
  /** 微信里的任务：只提示，不出授权卡。 */
  wechat?: boolean
}

const CONNECTOR_STATUS = new Set(['available', 'not_connected', 'expired', 'error', 'not_enabled', 'off'])

export function parseThreadConnector(raw: unknown): ThreadConnectorInfo | undefined {
  if (!isRec(raw)) return undefined
  const name = s(raw.name)
  const title = s(raw.title)
  const status = s(raw.status)
  if (!name || !/^[a-z][a-z0-9_-]{0,63}$/.test(name) || !title || !status || !CONNECTOR_STATUS.has(status))
    return undefined
  const out: ThreadConnectorInfo = { name, title, status: status as ThreadConnectorInfo['status'] }
  const kind = s(raw.kind)
  if (kind) out.kind = kind
  const action = s(raw.action)
  if (action) out.action = action
  if (raw.wechat === true) out.wechat = true
  return out
}

export interface ConnectorStepNotice {
  key: string
  /** not_enabled：公司没开通（无按钮）；off：你关掉了；wechat：微信里不能授权；reauth：自定义连接过期。 */
  kind: 'not_enabled' | 'off' | 'wechat' | 'reauth'
  title: string
  url?: string
}

/** 一组步骤里需要员工知道的连接情况（同一连接器只提示一次）。桌面与手机端共用；需要连接 / 重新授权由问题卡处理。 */
export function connectorStepNotices(
  steps: ReadonlyArray<{ connector?: ThreadConnectorInfo | undefined; reauth?: ThreadReauthInfo | undefined }>,
): ConnectorStepNotice[] {
  const out: ConnectorStepNotice[] = []
  const seen = new Set<string>()
  const push = (n: ConnectorStepNotice) => {
    if (seen.has(n.key)) return
    seen.add(n.key)
    out.push(n)
  }
  for (const s of steps) {
    const c = s.connector
    if (c) {
      if (c.status === 'not_enabled' || c.status === 'off') push({ key: `c:${c.name}`, kind: c.status, title: c.title })
      else if (c.wechat && (c.status === 'not_connected' || c.status === 'expired'))
        push({ key: `c:${c.name}`, kind: 'wechat', title: c.title })
    }
    const r = s.reauth
    if (r) push({ key: `r:${r.connectionId}`, kind: 'reauth', title: r.connection, ...(r.url ? { url: r.url } : {}) })
  }
  return out
}
