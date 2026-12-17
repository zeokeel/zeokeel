// 会话重建（刷新不丢对话，ADR-204）：服务端会话 + 事件快照 → 对话状态。

import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  initialConversationState,
} from './assistantThreadState.ts'
import { isTerminalTaskState } from './assistantThreadTask.ts'
import { seedTaskTiming } from './assistantThreadTiming.ts'
import type {
  AgentTaskEvent,
  AssistantConversationDetail,
  AssistantConversationTask,
  MessageAttachment,
} from './personalAssistant.ts'

// ---------- 会话重建（刷新不丢对话，ADR-204）----------

function syntheticStateEvent(task: AssistantConversationTask): AgentTaskEvent {
  return {
    taskId: task.id,
    seq: 0,
    at: task.updatedAt,
    type: 'state_change',
    payload: {
      to: task.state,
      ...(task.error ? { error: task.error } : {}),
      ...(task.waitingFor ? { waitingFor: task.waitingFor } : {}),
    },
  }
}

/**
 * 以服务端为准重建对话：按任务顺序写入用户消息；有事件快照的任务按事件完整重放（步骤、卡片、等待），
 * 没有快照的任务用会话消息里的助理回复 + 当前状态补一条说明。返回的 tasks 状态可直接用于续订进行中任务。
 */
export function hydrateConversation(
  detail: Pick<AssistantConversationDetail, 'messages' | 'tasks'>,
  snapshots: Readonly<Record<string, readonly AgentTaskEvent[]>> = {},
): ConversationState {
  const userText = new Map<string, string>()
  const assistantText = new Map<string, string>()
  const userFiles = new Map<string, MessageAttachment[]>()
  for (const m of detail.messages ?? []) {
    const tid = m.taskId ?? undefined
    if (!tid) continue
    if (m.role === 'user' && !userText.has(tid)) {
      userText.set(tid, m.text)
      if (Array.isArray(m.attachments) && m.attachments.length > 0) userFiles.set(tid, m.attachments)
    }
    if (m.role === 'assistant') assistantText.set(tid, m.text)
  }
  let state = initialConversationState()
  for (const task of detail.tasks ?? []) {
    state = appendUserMessage(
      state,
      task.id,
      userText.get(task.id) ?? task.goal,
      false,
      undefined,
      userFiles.get(task.id),
    )
    state = seedTaskTiming(state, task) // 用时以任务的创建 / 更新时间为准（ADR-331）
    const events = snapshots[task.id]
    if (events && events.length > 0) {
      for (const ev of events) state = applyAgentEvent(state, ev)
      const known = state.tasks?.[task.id]?.state
      if (known !== task.state) state = applyAgentEvent(state, { ...syntheticStateEvent(task), seq: 0 })
      continue
    }
    const reply = assistantText.get(task.id)?.trim()
    if (reply) {
      state = applyAgentEvent(state, {
        taskId: task.id,
        seq: 0,
        at: task.updatedAt,
        type: 'assistant_message',
        payload: { text: reply },
      })
    }
    state = applyAgentEvent(state, syntheticStateEvent(task))
  }
  const last = detail.tasks?.at(-1)
  if (last) {
    state = { ...state, taskId: last.id, taskState: last.state, terminal: isTerminalTaskState(last.state) }
  }
  return state
}
