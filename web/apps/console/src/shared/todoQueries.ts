import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { AppItemV2, TodoCountOutput } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'
import { useState } from 'react'
import { useApps } from './apps.ts'
import { idem, useAction } from './useAction.ts'

/** 统一待办的查询键前缀（platform.todo.*）。 */
export const TODO_KEY = 'todo'

export function useTodoCount() {
  const client = useApiClient()
  return useQuery({
    queryKey: [TODO_KEY, 'count'],
    queryFn: ({ signal }) => client.call<TodoCountOutput>('platform.todo.count', {}, { signal }),
    refetchInterval: 60_000,
  })
}

/** 外部待办 "标记完成"（platform.todo.dismiss）。 */
export function useDismissTodo() {
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, message } = useAction()
  const [dismissing, setDismissing] = useState<string | null>(null)
  const dismiss = (id: string, done: string) => {
    setDismissing(id)
    void run(async () => {
      await client.call('platform.todo.dismiss', { id }, idem())
      void message.success(done)
      await qc.invalidateQueries({ queryKey: [TODO_KEY] })
      await qc.invalidateQueries({ queryKey: ['me-pending'] }) // 待我处理汇总（ADR-246）
    }).finally(() => setDismissing(null))
  }
  return { dismiss, dismissing }
}

/** 应用列表（用于待办行的应用图标）。 */
export function useTodoApps(): AppItemV2[] {
  return (useApps().data ?? []) as AppItemV2[]
}
