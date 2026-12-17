// 移动端统一待办（ADR-092）：我的待办、抄送我的由服务端汇总（platform.todo.list）。
import { type TodoItem, todoTarget } from '@zeokeel/api-client'
import { notificationPath } from '../paths.ts'
import type { ApprovalTab } from './model.ts'

export function usesTodoList(tab: ApprovalTab): boolean {
  return tab === 'tasks' || tab === 'cc'
}

/** platform.todo.list 的参数：抄送页签只取抄送；站点内（/a/:app/todo）只取本应用。 */
export function todoListArgs(
  tab: ApprovalTab,
  app: string | null,
  cursor: string | undefined,
): Record<string, unknown> {
  return {
    limit: 20,
    ...(tab === 'cc' ? { source: 'cc' } : {}),
    ...(app ? { app } : {}),
    ...(cursor ? { cursor } : {}),
  }
}

export type TodoRowTarget = { kind: 'internal'; path: string } | { kind: 'external'; url: string } | null

/** 待办的打开方式：审批与抄送进入移动端审批详情；外部待办在新窗口打开 http(s) 地址。 */
export function todoRowTarget(item: Pick<TodoItem, 'source' | 'link' | 'url' | 'env'>): TodoRowTarget {
  const t = todoTarget(item)
  if (!t) return null
  if (t.kind === 'external') return t
  const path = notificationPath(t.link, t.env)
  return path ? { kind: 'internal', path } : null
}
