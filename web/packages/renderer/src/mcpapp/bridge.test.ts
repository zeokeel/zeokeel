import { describe, expect, it } from 'vitest'
import { createMcpAppBridge, MCP_APPS_PROTOCOL_VERSION, type Transport } from './bridge.ts'

/** 假宿主：记录 View 发出的消息，可以回复请求或推送通知。 */
function fakeHost() {
  const sent: Record<string, unknown>[] = []
  let handler: ((msg: unknown) => void) | undefined
  const transport: Transport = {
    send: (msg) => {
      sent.push(msg as Record<string, unknown>)
    },
    listen: (h) => {
      handler = h
      return () => {
        handler = undefined
      }
    },
  }
  return {
    transport,
    sent,
    deliver: (msg: unknown) => handler?.(msg),
    get listening() {
      return handler !== undefined
    },
  }
}

const tick = () => new Promise((r) => setTimeout(r, 0))

describe('MCP Apps 桥（io.modelcontextprotocol/ui，postMessage 上的 JSON-RPC，第 12.8 节）', () => {
  it('connect：发送 ui/initialize，收到结果后发送 initialized 通知', async () => {
    const h = fakeHost()
    const b = createMcpAppBridge(h.transport)
    const p = b.connect({ name: 'zeokeel', version: '1' })
    const req = h.sent[0]
    expect(req).toMatchObject({
      jsonrpc: '2.0',
      method: 'ui/initialize',
      params: { protocolVersion: MCP_APPS_PROTOCOL_VERSION, appInfo: { name: 'zeokeel', version: '1' } },
    })
    h.deliver({
      jsonrpc: '2.0',
      id: req?.id,
      result: { protocolVersion: MCP_APPS_PROTOCOL_VERSION, hostContext: { locale: 'en-US' } },
    })
    const res = await p
    expect(res.hostContext?.locale).toBe('en-US')
    expect(h.sent[1]).toEqual({ jsonrpc: '2.0', method: 'ui/notifications/initialized', params: {} })
  })

  it('callTool：发送 tools/call，按 id 匹配响应；错误响应变为异常', async () => {
    const h = fakeHost()
    const b = createMcpAppBridge(h.transport)
    const p1 = b.callTool('customer_create', { name: 'a' })
    const p2 = b.callTool('customer_update', { id: 'x' })
    const [r1, r2] = h.sent
    expect(r1).toMatchObject({ method: 'tools/call', params: { name: 'customer_create', arguments: { name: 'a' } } })
    expect(r1?.id).not.toBe(r2?.id)
    h.deliver({ jsonrpc: '2.0', id: r2?.id, error: { code: -32602, message: '工具不存在' } })
    h.deliver({
      jsonrpc: '2.0',
      id: r1?.id,
      result: { content: [{ type: 'text', text: 'ok' }], structuredContent: { id: 'r1' } },
    })
    await expect(p2).rejects.toThrow('工具不存在')
    await expect(p1).resolves.toMatchObject({ structuredContent: { id: 'r1' } })
  })

  it('宿主通知：tool-input 与 tool-result 交给订阅者；取消订阅后不再收到', async () => {
    const h = fakeHost()
    const b = createMcpAppBridge(h.transport)
    const inputs: unknown[] = []
    const results: unknown[] = []
    const off = b.on('ui/notifications/tool-input', (p) => inputs.push(p))
    b.on('ui/notifications/tool-result', (p) => results.push(p))
    h.deliver({ jsonrpc: '2.0', method: 'ui/notifications/tool-input', params: { arguments: { name: 'a' } } })
    h.deliver({ jsonrpc: '2.0', method: 'ui/notifications/tool-result', params: { content: [], isError: true } })
    off()
    h.deliver({ jsonrpc: '2.0', method: 'ui/notifications/tool-input', params: { arguments: { name: 'b' } } })
    expect(inputs).toEqual([{ arguments: { name: 'a' } }])
    expect(results).toEqual([{ content: [], isError: true }])
  })

  it('宿主请求：ping 与 ui/resource-teardown 回复空结果；未知请求回复 -32601；非 JSON-RPC 消息忽略', async () => {
    const h = fakeHost()
    createMcpAppBridge(h.transport)
    h.deliver({ jsonrpc: '2.0', id: 7, method: 'ping' })
    h.deliver({ jsonrpc: '2.0', id: 8, method: 'ui/resource-teardown', params: {} })
    h.deliver({ jsonrpc: '2.0', id: 9, method: 'no/such' })
    h.deliver('garbage')
    h.deliver({ id: 10, method: 'ping' })
    await tick()
    expect(h.sent).toEqual([
      { jsonrpc: '2.0', id: 7, result: {} },
      { jsonrpc: '2.0', id: 8, result: {} },
      { jsonrpc: '2.0', id: 9, error: { code: -32601, message: 'Method not found: no/such' } },
    ])
  })

  it('notifySize 发送 size-changed；close 停止监听', () => {
    const h = fakeHost()
    const b = createMcpAppBridge(h.transport)
    b.notifySize(320, 480)
    expect(h.sent[0]).toEqual({
      jsonrpc: '2.0',
      method: 'ui/notifications/size-changed',
      params: { width: 320, height: 480 },
    })
    b.close()
    expect(h.listening).toBe(false)
  })
})
