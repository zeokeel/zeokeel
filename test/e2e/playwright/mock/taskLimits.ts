// 单个任务的上限与优雅收尾（第 20.3.7 节，ADR-307～310）的模拟：
// 对话剧本（消息含 "步骤较多"）：查询几步 → 阶段性结论 → blocked(budget_exhausted)；员工点 "继续"（platform.agent.task.resume）
// → budget_extended → 接着完成。
import type { Args, MockBackend } from './backend.ts'

type Push<T> = (t: T, type: string, payload?: Record<string, unknown>) => void
type Finish<T> = (t: T, text: string) => void

const continuations = new Map<string, () => void>()

export const BUDGET_STOP_MESSAGE =
  '这个任务步骤较多，已达到单次任务的上限。上面是目前的进展，点“继续”可以接着完成；如需调整上限请联系管理员。'

export function budgetScript<T extends { id: string; goal: string }>(t: T, push: Push<T>, finish: Finish<T>): boolean {
  if (!t.goal.includes('步骤较多')) return false
  for (let i = 1; i <= 3; i++) {
    push(t, 'tool_started', {
      turnSeq: i,
      callId: `b${i}`,
      capabilityId: 'crm.customer.list',
      title: `查询客户（第 ${i} 页）`,
      sideEffect: false,
    })
    push(t, 'tool_result', { callId: `b${i}`, capabilityId: 'crm.customer.list', ok: true })
  }
  push(t, 'budget_stop', { kind: 'model_calls' })
  push(t, 'assistant_message', {
    seq: 4,
    text: '目前已核对前 3 页共 60 位客户，其中 4 位缺少联系电话。剩下的客户还没有核对。',
  })
  push(t, 'state_change', { to: 'blocked', error: { reason: 'budget_exhausted', message: BUDGET_STOP_MESSAGE } })
  continuations.set(t.id, () => {
    push(t, 'budget_extended', { grants: 1 })
    push(t, 'state_change', { to: 'running' })
    finish(t, '剩下的 40 位客户也核对完了：共 6 位缺少联系电话，名单已整理好。')
  })
  return true
}

/** platform.agent.task.resume：只处理本剧本里的任务。 */
export function installBudgetResume(b: MockBackend) {
  b.on('platform.agent.task.resume', (a: Args) => {
    const id = String(a.taskId ?? '')
    const next = continuations.get(id)
    if (!next) return { taskId: id }
    continuations.delete(id)
    next()
    return { taskId: id, state: 'running' }
  })
}
