import { useQuery } from '@tanstack/react-query'
import { cancelAgentTask, getAgentTask, resolveAgentTaskEffect, resumeAgentTask } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, tokens } from '@zeokeel/ui'
import { Button, Dialog, Toast } from 'antd-mobile'
import { idem } from '../client.ts'

export const blockedDetailKey = (taskId: string) => ['platform.agent.task.get', taskId, 'effects'] as const

/**
 * 移动端阻塞卡（ADR-199、ADR-218）：与桌面一致——有中断的命令（任务详情的 pendingEffects）时列出命令，
 * 由员工选择「重新执行 / 跳过」；没有时（普通阻塞或旧后端）是「继续 / 停止」。active 为 false（任务已不再阻塞）时只显示说明。
 */
export function BlockedCard({
  taskId,
  active,
  message,
  reason,
}: {
  taskId: string
  active: boolean
  message: string
  /** 任务 error.reason；budget_exhausted（达到单次任务上限，ADR-308）时显示一键「继续」。 */
  reason?: string
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const detail = useQuery({
    queryKey: blockedDetailKey(taskId),
    enabled: active,
    retry: false,
    queryFn: ({ signal }) => getAgentTask(client, taskId, { signal }),
  })
  const effects = detail.data?.pendingEffects ?? []

  const run = async (confirmText: string | undefined, fn: () => Promise<unknown>, done?: string) => {
    if (confirmText && !(await Dialog.confirm({ content: confirmText }))) return
    try {
      await fn()
      if (done) Toast.show({ icon: 'success', content: done })
      void detail.refetch()
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    }
  }
  const stop = (
    <Button
      size="small"
      data-action="m-blocked-stop"
      onClick={() => void run(t('mobile.assistant.stopConfirm'), () => cancelAgentTask(client, taskId, idem()))}
    >
      {t('mobile.assistant.stop')}
    </Button>
  )

  if (reason === 'budget_exhausted') {
    return (
      <div className="m-assistant-card" data-zk="m-assistant-budget">
        <strong>{t('mobile.assistant.budgetTitle')}</strong>
        <span>{message}</span>
        {active && (
          <div style={{ display: 'flex', gap: tokens.space[2] }}>
            <Button
              color="primary"
              size="small"
              data-action="m-budget-continue"
              onClick={() =>
                void run(undefined, () => resumeAgentTask(client, taskId, { acknowledgeEffects: true, ...idem() }))
              }
            >
              {t('mobile.assistant.budgetContinue')}
            </Button>
          </div>
        )}
      </div>
    )
  }

  return (
    <div className="m-assistant-card" data-zk="m-assistant-blocked">
      <strong>{t('mobile.assistant.blockedTitle')}</strong>
      <span>{message}</span>
      {active && effects.length > 0 && (
        <>
          <span className="m-assistant-note">{t('mobile.assistant.effectsHint')}</span>
          {effects.map((e) => (
            <pre key={e.callId} className="m-assistant-effect" data-zk="m-assistant-pending-effect">
              {e.command ?? t('mobile.assistant.effectOperation')}
            </pre>
          ))}
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}>
            <Button
              color="primary"
              size="small"
              data-action="m-effect-rerun"
              onClick={() =>
                void run(
                  t('mobile.assistant.rerunConfirm'),
                  () => resolveAgentTaskEffect(client, taskId, 'rerun', idem()),
                  t('mobile.assistant.rerunDone'),
                )
              }
            >
              {t('mobile.assistant.rerun')}
            </Button>
            <Button
              size="small"
              data-action="m-effect-skip"
              onClick={() =>
                void run(
                  undefined,
                  () => resolveAgentTaskEffect(client, taskId, 'skip', idem()),
                  t('mobile.assistant.skipDone'),
                )
              }
            >
              {t('mobile.assistant.skip')}
            </Button>
            {stop}
          </div>
        </>
      )}
      {active && effects.length === 0 && (
        <div style={{ display: 'flex', gap: tokens.space[2] }}>
          <Button
            color="primary"
            size="small"
            data-action="m-blocked-resume"
            onClick={() =>
              void run(t('mobile.assistant.resumeConfirm'), () =>
                resumeAgentTask(client, taskId, { acknowledgeEffects: true, ...idem() }),
              )
            }
          >
            {t('mobile.assistant.resume')}
          </Button>
          {stop}
        </div>
      )}
    </div>
  )
}
