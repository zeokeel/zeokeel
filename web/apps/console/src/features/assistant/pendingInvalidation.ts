import type { QueryClient } from '@tanstack/react-query'
import { type AgentEventsResult, type AgentTaskEvent, assistantThread } from '@zeokeel/api-client'
import { TODO_KEY } from '../../shared/todoQueries.ts'
import { ME_PENDING_KEY } from '../pending/queries.ts'
import { TASK_LIST_KEY } from './personalAssistant.ts'

/** 待我处理汇总、待办计数、任务列表（含顶栏任务中心）立即失效。 */
function invalidatePending(qc: QueryClient): void {
  for (const queryKey of [ME_PENDING_KEY, [TODO_KEY], TASK_LIST_KEY])
    void qc.invalidateQueries({ queryKey: [...queryKey] })
}

/**
 * 任务进入或离开等员工处理（确认、回答、审批）时，让侧栏"待我处理"角标与待办计数立即更新（fix8 X2）。
 * 停止后减少的方向见 stopTasks（N7，ADR-374）。
 */
export function invalidatePendingOnEvent(qc: QueryClient, event: AgentTaskEvent): void {
  if (assistantThread.changesPendingWork(event)) invalidatePending(qc)
}

/** 事件流以等待状态收尾时同样失效（流结束时补发的结果）。 */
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
