import type { assistantThread } from '@zeokeel/api-client'

type ConversationState = assistantThread.ConversationState
type ChatEntry = assistantThread.ChatEntry

/** 条目上的处理入口（ADR-208：手机上也不留死路）。 */
export type EntryAction =
  | { kind: 'confirm'; id: string }
  | { kind: 'todo' }
  | { kind: 'blocked'; taskId: string }
  | { kind: 'retry'; goal: string }

export function entryAction(entry: ChatEntry, state: ConversationState): EntryAction | undefined {
  if (entry.kind !== 'notice') return undefined
  const taskState = state.tasks?.[entry.taskId]?.state
  const n = entry.notice ?? {}
  switch (entry.noticeCode) {
    case 'waiting_approval':
      if (n.resolved) return undefined
      if (n.waitingForType === 'confirmation' && n.waitingId) return { kind: 'confirm', id: n.waitingId }
      return { kind: 'todo' }
    case 'blocked':
      return taskState === 'blocked' ? { kind: 'blocked', taskId: entry.taskId } : undefined
    case 'failed': {
      const goal = state.entries.find((e) => e.taskId === entry.taskId && e.kind === 'user')?.text
      return goal ? { kind: 'retry', goal } : undefined
    }
    default:
      return undefined
  }
}

/** 发送状态（判别联合，取代零散布尔）。 */
export type SendState = { status: 'idle' } | { status: 'sending' } | { status: 'failed'; error: unknown }
export type SendEvent = { type: 'send' } | { type: 'done' } | { type: 'failed'; error: unknown } | { type: 'edit' }

export function sendReducer(s: SendState, e: SendEvent): SendState {
  switch (e.type) {
    case 'send':
      return s.status === 'sending' ? s : { status: 'sending' }
    case 'done':
      return { status: 'idle' }
    case 'failed':
      return { status: 'failed', error: e.error }
    case 'edit':
      return s.status === 'failed' ? { status: 'idle' } : s
  }
}
