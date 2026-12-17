import { type QueryClient, useQueryClient } from '@tanstack/react-query'
import { ApiError, assistantThread, cancelAgentTask } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { App } from 'antd'
import { useCallback, useState } from 'react'
import { TODO_KEY } from '../../shared/todoQueries.ts'
import { idem } from '../../shared/useAction.ts'
import { ME_PENDING_KEY } from '../pending/queries.ts'
import { type ConversationState, TASK_LIST_KEY } from './personalAssistant.ts'
import { CONVERSATION_LIST_KEY } from './useAssistantThread.ts'

type Caller = Parameters<typeof cancelAgentTask>[0]

/**
 * 取消这些任务（恰好已结束的 conflict 视为成功）；成功后让 "待我处理" 汇总、待办计数、任务列表（含顶栏任务中心）
 * 与会话列表立即失效（N7，ADR-374：等待中停止后侧栏角标不再停在旧数）。失败时抛出，不刷新。
 */
export async function stopTasks(client: Caller, qc: QueryClient, ids: readonly string[]): Promise<void> {
  await Promise.all(
    ids.map((id) =>
      cancelAgentTask(client, id, idem()).catch((e: unknown) => {
        if (e instanceof ApiError && e.body.code === 'conflict') return
        throw e
      }),
    ),
  )
  for (const queryKey of [ME_PENDING_KEY, [TODO_KEY], TASK_LIST_KEY, CONVERSATION_LIST_KEY])
    void qc.invalidateQueries({ queryKey: [...queryKey] })
}

/** 输入区 "停止" 的状态与动作（ADR-324）。 */
export interface StopControl {
  /** 当前对话有可以停止的任务（排队 / 执行中，或等你回答 / 确认 / 暂停中）。 */
  running: boolean
  /** 可停止的任务都在等员工处理（停止 = 放弃这件事；Esc 不触发，B6）。 */
  waiting?: boolean
  stopping: boolean
  stop: () => void
}

/**
 * 停止生成：取消当前对话所有未结束的任务（platform.agent.task.cancel），含等你回答 / 确认的（B6，ADR-367）。
 * 任务恰好已结束（conflict）视为成功；其他失败给业务提示。停止后的界面变化由任务事件（cancelled）驱动。
 */
export function useStopGeneration(chat: ConversationState): StopControl {
  const client = useApiClient()
  const { t } = useTranslation()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const ids = assistantThread.stoppableTaskIds(chat)
  const waiting = ids.length > 0 && assistantThread.runningTaskIds(chat).length === 0
  const key = ids.join(',')
  const [stopping, setStopping] = useState<string | undefined>()
  // biome-ignore lint/correctness/useExhaustiveDependencies: 以任务集合为准
  const stop = useCallback(() => {
    if (ids.length === 0 || stopping === key) return
    setStopping(key)
    void stopTasks(client, qc, ids).catch(() => {
      setStopping(undefined)
      void message.error(t('assistantStream.stopFailed'))
    })
  }, [client, qc, key, stopping])
  return { running: ids.length > 0, waiting, stopping: ids.length > 0 && stopping === key, stop }
}
