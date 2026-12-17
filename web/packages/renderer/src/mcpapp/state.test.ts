import { describe, expect, it } from 'vitest'
import { initialState, reduce } from './state.ts'

const schema = { type: 'object', properties: { name: { type: 'string' } } }

describe('MCP Apps 页面状态', () => {
  it('宿主转发的工具参数作为表单初值；工具结果显示在页面中', () => {
    let s = initialState()
    s = reduce(s, { type: 'input', args: { name: 'a', extra: 1 } }, schema)
    expect(s.data).toEqual({ name: 'a' })
    expect(s.hasInput).toBe(true)
    s = reduce(s, { type: 'result', result: { content: [{ type: 'text', text: '缺少名称' }], isError: true } }, schema)
    expect(s.result).toEqual({ ok: false, text: '缺少名称' })
  })

  it('编辑后提交：提交中清除旧结果；完成或出错后结束提交', () => {
    let s = reduce(initialState(), { type: 'change', data: { name: 'b' } }, schema)
    s = reduce(s, { type: 'submit' }, schema)
    expect(s).toMatchObject({ submitting: true, data: { name: 'b' } })
    expect(s.result).toBeUndefined()
    const done = reduce(s, { type: 'result', result: { structuredContent: { id: 'r' } } }, schema)
    expect(done).toMatchObject({ submitting: false, submitted: true, result: { ok: true, data: { id: 'r' } } })
    const failed = reduce(s, { type: 'error', message: '网络错误' }, schema)
    expect(failed).toMatchObject({ submitting: false, result: { ok: false, text: '网络错误' } })
  })
})

describe('bufferHostEvents：组件挂载前收到的宿主通知不丢失', () => {
  it('缓存 tool-input 与 tool-result，取出后停止缓存', async () => {
    const { createMcpAppBridge } = await import('./bridge.ts')
    const { bufferHostEvents } = await import('./state.ts')
    let deliver: (m: unknown) => void = () => {}
    const bridge = createMcpAppBridge({
      send: () => {},
      listen: (h) => {
        deliver = h
        return () => {}
      },
    })
    const buf = bufferHostEvents(bridge)
    deliver({ jsonrpc: '2.0', method: 'ui/notifications/tool-input', params: { arguments: { name: 'a' } } })
    deliver({ jsonrpc: '2.0', method: 'ui/notifications/tool-result', params: { isError: true, content: [] } })
    expect(buf.drain()).toEqual([
      { type: 'input', args: { name: 'a' } },
      { type: 'result', result: { isError: true, content: [] } },
    ])
    deliver({ jsonrpc: '2.0', method: 'ui/notifications/tool-input', params: {} })
    expect(buf.drain()).toEqual([])
  })
})
