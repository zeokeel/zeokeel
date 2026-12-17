// MCP Apps 页面状态（纯函数，组件用 useReducer）。
import type { CallToolResult, McpAppBridge } from './bridge.ts'
import { initialData, type ResultView, resultView } from './config.ts'

export interface McpAppState {
  /** 表单数据（审批卡片中为 decide 的参数）。 */
  data: Record<string, unknown>
  /** 已收到宿主转发的工具参数。 */
  hasInput: boolean
  result?: ResultView
  submitting: boolean
  /** 本页面已经提交过（之后的结果来自页面提交）。 */
  submitted: boolean
}

export type McpAppEvent =
  | { type: 'input'; args?: Record<string, unknown> }
  | { type: 'change'; data: Record<string, unknown> }
  | { type: 'submit' }
  | { type: 'result'; result: CallToolResult }
  | { type: 'error'; message: string }

export function initialState(): McpAppState {
  return { data: {}, hasInput: false, submitting: false, submitted: false }
}

export function reduce(s: McpAppState, e: McpAppEvent, schema: Record<string, unknown>): McpAppState {
  switch (e.type) {
    case 'input':
      return { ...s, data: initialData(e.args, schema), hasInput: true }
    case 'change':
      return { ...s, data: e.data }
    case 'submit': {
      const { result: _, ...rest } = s
      return { ...rest, submitting: true }
    }
    case 'result':
      return { ...s, result: resultView(e.result), submitting: false, submitted: s.submitted || s.submitting }
    case 'error':
      return { ...s, result: { ok: false, text: e.message }, submitting: false }
  }
}

/** hostEvent：宿主通知 → 页面事件。 */
export function inputEvent(p: { arguments?: Record<string, unknown> }): McpAppEvent {
  return p.arguments ? { type: 'input', args: p.arguments } : { type: 'input' }
}

/**
 * bufferHostEvents：在页面组件挂载前缓存宿主通知（宿主可能在 initialized 之后立即发送 tool-input）。
 * drain 取出已缓存的事件并停止缓存；组件应先订阅再 drain，期间不会漏掉消息（单线程）。
 */
export function bufferHostEvents(bridge: McpAppBridge): { drain(): McpAppEvent[] } {
  let events: McpAppEvent[] = []
  const offs = [
    bridge.on('ui/notifications/tool-input', (p) => events.push(inputEvent(p))),
    bridge.on('ui/notifications/tool-result', (r) => events.push({ type: 'result', result: r })),
  ]
  return {
    drain() {
      for (const off of offs) off()
      const out = events
      events = []
      return out
    },
  }
}
