import type { ThreadMessageLike } from '@assistant-ui/react'
import { type DslProposal, isRecord } from '@zeokeel/api-client'
import type { MessageView } from './store.ts'

/** 变更提议在 assistant-ui 中作为 data 片段渲染的名称。 */
export const PROPOSAL_PART = 'proposal'
/** 追问（v2）的 data 片段名称；data 为 {messageId, questions}。 */
export const QUESTION_PART = 'question'

type Part = Exclude<ThreadMessageLike['content'], string>[number]
type JsonObject = { readonly [k: string]: never }

function status(m: MessageView): ThreadMessageLike['status'] {
  if (m.role !== 'assistant') return undefined
  switch (m.status) {
    case 'running':
      return { type: 'running' }
    case 'complete':
      return { type: 'complete', reason: 'stop' }
    case 'incomplete':
      return { type: 'incomplete', reason: 'cancelled' }
    case 'error':
      return { type: 'incomplete', reason: 'error', error: m.error?.message ?? '' }
  }
}

/** 把面板中的消息转换为 assistant-ui 的 ThreadMessageLike（外部存储运行时的 convertMessage）。 */
export function toThreadMessage(m: MessageView): ThreadMessageLike {
  const content = m.parts.map((p): Part => {
    if (p.type === 'text') return { type: 'text', text: p.text }
    if (p.type === 'proposal') return { type: `data-${PROPOSAL_PART}`, data: p.proposal }
    if (p.type === 'question')
      return { type: `data-${QUESTION_PART}`, data: { messageId: m.id, questions: p.questions } }
    return {
      type: 'tool-call',
      toolCallId: p.id,
      toolName: p.tool,
      args: (isRecord(p.args) ? p.args : { value: p.args }) as JsonObject,
      result: p.ok === undefined && !p.error ? undefined : (p.result ?? p.error ?? null),
      isError: p.ok === false,
      // 原始片段（含确认指引），供工具调用卡片展示
      artifact: p,
    }
  })
  const createdAt = new Date(m.createdAt)
  return {
    id: m.id,
    role: m.role,
    content,
    ...(Number.isNaN(createdAt.getTime()) ? {} : { createdAt }),
    ...(m.role === 'assistant' ? { status: status(m) } : {}),
  }
}

/** 变更提议可以发布：校验通过、有迁移计划、计划可执行且没有阻止项（与 DSL 编辑器的发布条件一致，第 12.5 节）。 */
export function canPublishProposal(p: DslProposal): boolean {
  if (p.validation.errors.length > 0 || !p.plan) return false
  return p.plan.executable && (p.plan.plan?.blocked ?? []).length === 0
}

/** 发给模型的工具名去掉了 <app>. 前缀（第 10.2 节、第 14.3 节）；还原为能力 ID。 */
export function toolCapability(app: string, tool: string): string {
  return `${app}.${tool}`
}
