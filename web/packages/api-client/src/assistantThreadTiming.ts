// 任务用时（回答操作栏 "共 21 秒"，第 21.3.4.5 节，ADR-331、374）：从事件时间与任务的创建 / 更新时间推出开始与结束。
// 独立成文件，避免 assistantThread 与 assistantMessageActions 互相引用。

interface TimingTask {
  state?: string
  lastSeq: number
  startedAt?: string
  endedAt?: string
}
interface TimingState {
  tasks?: Record<string, TimingTask>
}
interface TimingEvent {
  taskId: string
  at: string
  type: string
  payload?: Record<string, unknown> | null
}

const TERMINAL = new Set(['done', 'failed', 'cancelled'])

function patch<S extends TimingState>(state: S, taskId: string, p: Partial<TimingTask>): S {
  const prev = state.tasks?.[taskId] ?? { lastSeq: 0 }
  return { ...state, tasks: { ...(state.tasks ?? {}), [taskId]: { ...prev, ...p } } }
}

/** 归约一条事件：第一条带时间的事件为开始，进入终态的 state_change 为结束。 */
export function trackTaskTiming<S extends TimingState>(state: S, event: TimingEvent): S {
  if (!event.at) return state
  const info = state.tasks?.[event.taskId]
  let next = state
  if (!info?.startedAt) next = patch(next, event.taskId, { startedAt: event.at })
  if (event.type === 'state_change') {
    const to = typeof event.payload?.to === 'string' ? event.payload.to : ''
    if (TERMINAL.has(to)) next = patch(next, event.taskId, { endedAt: event.at })
  }
  return next
}

/** 重建对话时：以任务的创建时间为开始，终态任务的更新时间为结束。 */
export function seedTaskTiming<S extends TimingState>(
  state: S,
  task: { id: string; state: string; createdAt: string; updatedAt: string },
): S {
  return patch(state, task.id, {
    startedAt: task.createdAt,
    ...(TERMINAL.has(task.state) ? { endedAt: task.updatedAt } : {}),
  })
}
