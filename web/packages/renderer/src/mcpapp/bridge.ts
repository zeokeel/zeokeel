// MCP Apps 视图端（扩展 io.modelcontextprotocol/ui，规格第 12.8 节）：与宿主之间是 postMessage 上的 JSON-RPC 2.0。
// 视图 → 宿主：ui/initialize、ui/notifications/initialized、tools/call、ui/notifications/size-changed；
// 宿主 → 视图：ui/notifications/tool-input、ui/notifications/tool-result、ui/resource-teardown、ping。
// iframe 中的提交由宿主代发 tools/call，不算人工确认（第 10.6.1 节）。

export const MCP_APPS_PROTOCOL_VERSION = '2026-01-26'

/** 消息通道：发送一条 JSON-RPC 消息；监听宿主消息，返回取消监听的函数。 */
export interface Transport {
  send(msg: unknown): void
  listen(handler: (msg: unknown) => void): () => void
}

export interface AppInfo {
  name: string
  version: string
}

/** ui/initialize 的结果（只列出用到的字段）。 */
export interface InitializeResult {
  protocolVersion?: string
  hostContext?: { locale?: string; theme?: 'light' | 'dark'; [k: string]: unknown }
  [k: string]: unknown
}

/** tools/call 的结果（MCP CallToolResult）。 */
export interface CallToolResult {
  content?: { type: string; text?: string }[]
  structuredContent?: Record<string, unknown>
  isError?: boolean
}

export interface ToolInputParams {
  arguments?: Record<string, unknown>
}

interface NotificationParams {
  'ui/notifications/tool-input': ToolInputParams
  'ui/notifications/tool-result': CallToolResult
}

export interface McpAppBridge {
  connect(appInfo: AppInfo): Promise<InitializeResult>
  callTool(name: string, args: Record<string, unknown>): Promise<CallToolResult>
  on<M extends keyof NotificationParams>(method: M, cb: (params: NotificationParams[M]) => void): () => void
  notifySize(width: number, height: number): void
  close(): void
}

/** JSON-RPC 错误响应转成的异常。 */
export class RpcError extends Error {
  readonly code: number
  readonly data: unknown
  constructor(code: number, message: string, data?: unknown) {
    super(message)
    this.code = code
    this.data = data
  }
}

interface Rpc {
  jsonrpc: '2.0'
  id?: number | string
  method?: string
  params?: unknown
  result?: unknown
  error?: { code: number; message: string; data?: unknown }
}

function isRpc(m: unknown): m is Rpc {
  return typeof m === 'object' && m !== null && (m as Rpc).jsonrpc === '2.0'
}

const EMPTY_RESULT_REQUESTS = new Set(['ping', 'ui/resource-teardown'])

export function createMcpAppBridge(t: Transport): McpAppBridge {
  let nextId = 1
  const pending = new Map<number | string, { resolve: (v: unknown) => void; reject: (e: Error) => void }>()
  const subs = new Map<string, Set<(p: never) => void>>()

  const onMessage = (m: unknown) => {
    if (!isRpc(m)) return
    if (m.method === undefined) {
      // 对视图请求的响应
      const p = m.id === undefined ? undefined : pending.get(m.id)
      if (!p || m.id === undefined) return
      pending.delete(m.id)
      if (m.error) p.reject(new RpcError(m.error.code, m.error.message, m.error.data))
      else p.resolve(m.result)
      return
    }
    if (m.id !== undefined) {
      // 宿主发来的请求
      if (EMPTY_RESULT_REQUESTS.has(m.method)) t.send({ jsonrpc: '2.0', id: m.id, result: {} })
      else t.send({ jsonrpc: '2.0', id: m.id, error: { code: -32601, message: `Method not found: ${m.method}` } })
      return
    }
    for (const cb of subs.get(m.method) ?? []) cb(m.params as never)
  }
  const stop = t.listen(onMessage)

  const request = <R>(method: string, params: unknown): Promise<R> =>
    new Promise<R>((resolve, reject) => {
      const id = nextId++
      pending.set(id, { resolve: resolve as (v: unknown) => void, reject })
      t.send({ jsonrpc: '2.0', id, method, params })
    })
  const notify = (method: string, params: unknown) => t.send({ jsonrpc: '2.0', method, params })

  return {
    async connect(appInfo) {
      const res = await request<InitializeResult>('ui/initialize', {
        protocolVersion: MCP_APPS_PROTOCOL_VERSION,
        appInfo,
        appCapabilities: {},
      })
      notify('ui/notifications/initialized', {})
      return res
    },
    callTool: (name, args) => request<CallToolResult>('tools/call', { name, arguments: args }),
    on(method, cb) {
      let set = subs.get(method)
      if (!set) {
        set = new Set()
        subs.set(method, set)
      }
      const fn = cb as (p: never) => void
      set.add(fn)
      return () => {
        set.delete(fn)
      }
    },
    notifySize: (width, height) => notify('ui/notifications/size-changed', { width, height }),
    close: stop,
  }
}

/** windowTransport：iframe 与父窗口（宿主）之间的 postMessage；只接收来自父窗口的消息。 */
export function windowTransport(win: Window = window): Transport {
  return {
    send: (msg) => win.parent.postMessage(msg, '*'),
    listen(handler) {
      const fn = (e: MessageEvent) => {
        if (e.source === win.parent) handler(e.data)
      }
      win.addEventListener('message', fn)
      return () => win.removeEventListener('message', fn)
    },
  }
}
