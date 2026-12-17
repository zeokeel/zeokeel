import type { QueryClient } from '@tanstack/react-query'
import { type AgentEventsResult, type AgentTaskEvent, assistantThread } from '@zeokeel/api-client'

/** 待我处理汇总、待办计数、任务列表（与 N7 停止后刷新的查询同一组）。 */
const PENDING_KEYS = [['me-pending'], ['todo'], ['platform.agent.task.list']]

function invalidatePending(qc: QueryClient): void {
  for (const queryKey of PENDING_KEYS) void qc.invalidateQueries({ queryKey })
}

/** 任务进入或离开等员工处理（确认、回答、审批）时，"待我处理"数字立即更新（fix8 X2）。 */
export function invalidatePendingOnEvent(qc: QueryClient, event: AgentTaskEvent): void {
  if (assistantThread.changesPendingWork(event)) invalidatePending(qc)
}

/** 事件流以等待状态收尾时同样失效。 */
export function invalidatePendingOnResult(qc: QueryClient, result: AgentEventsResult): void {
  if (
    assistantThread.changesPendingWork({
      taskId: result.taskId,
      seq: result.lastSeq,
      at: '',
      type: 'state_change',
      payload: { to: result.state },
    })
  )
    invalidatePending(qc)
}
