import type { AssistantMessage, AssistantPart, AssistantStreamEvent, ConfirmationOutcome } from '@zeokeel/api-client'

type ToolPart = Extract<AssistantPart, { type: 'tool_call' }>

/** 把一条流式事件应用到正在生成的助手消息上（不修改原对象）。 */
export function applyEvent(m: AssistantMessage, e: AssistantStreamEvent): AssistantMessage {
  switch (e.type) {
    case 'text_delta': {
      const last = m.parts.at(-1)
      if (last?.type === 'text') {
        return { ...m, parts: [...m.parts.slice(0, -1), { type: 'text', text: last.text + e.delta }] }
      }
      return { ...m, parts: [...m.parts, { type: 'text', text: e.delta }] }
    }
    case 'tool_call':
      return { ...m, parts: [...m.parts, { type: 'tool_call', id: e.id, tool: e.tool, args: e.args }] }
    case 'tool_result': {
      const { type: _t, id, ...rest } = e
      return updateTool(m, id, (p) => ({ ...p, ...rest }))
    }
    case 'proposal':
      return { ...m, parts: [...m.parts, { type: 'proposal', proposal: e.proposal }] }
    case 'question':
      return { ...m, parts: [...m.parts, { type: 'question', questions: e.questions }] }
    case 'done':
      return e.messageId ? { ...m, id: e.messageId } : m
    default:
      return m
  }
}

function updateTool(m: AssistantMessage, id: string, f: (p: ToolPart) => ToolPart): AssistantMessage {
  const i = m.parts.findIndex((p) => p.type === 'tool_call' && p.id === id)
  if (i < 0) return m
  const parts = [...m.parts]
  parts[i] = f(parts[i] as ToolPart)
  return { ...m, parts }
}

/**
 * 用户在确认对话框中处理了助手发起的、需要人工确认的工具调用（第 10.6.2 节第 1 条）后，更新该调用的展示状态。
 * 关闭对话框（cancelled）不撤销确认，保持原状，用户可以再次打开。
 */
export function setToolOutcome(m: AssistantMessage, id: string, o: ConfirmationOutcome): AssistantMessage {
  if (o.status === 'cancelled') return m
  return updateTool(m, id, ({ confirmation: _c, error: _e, result: _r, ...p }) =>
    o.status === 'executed'
      ? { ...p, ok: true, result: o.result }
      : {
          ...p,
          ok: false,
          error: o.error ?? { code: 'confirmation_unavailable', message: o.status, retryable: false },
        },
  )
}
