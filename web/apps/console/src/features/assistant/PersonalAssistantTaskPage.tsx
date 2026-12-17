import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, cancelAgentTask, getAgentTask, getAgentTaskEvents } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, PageHeader, tokens } from '@zeokeel/ui'
import { Button, Card, Popconfirm, Skeleton, Space } from 'antd'
import { Link, useParams } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { TaskDetailView } from './PersonalAssistantTaskParts.tsx'
import { isTerminalTaskState, TASK_LIST_KEY, taskDetailKey, taskEventsKey } from './personalAssistant.ts'

/** /assistant/tasks/:taskId：任务详情深链（状态/目标/时间线 turns+events/错误/产出物；可取消；非终态轮询刷新）。 */
export function PersonalAssistantTaskPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { taskId = '' } = useParams<{ taskId: string }>()
  const { busy, run, message } = useAction()

  const detailQ = useQuery({
    queryKey: taskDetailKey(taskId),
    queryFn: ({ signal }) => getAgentTask(client, taskId, { signal }),
    enabled: taskId !== '',
    retry: false,
    refetchInterval: (q) => {
      const d = q.state.data
      return d && !isTerminalTaskState(d.state) ? 3000 : false
    },
  })
  const eventsQ = useQuery({
    queryKey: taskEventsKey(taskId),
    queryFn: ({ signal }) => getAgentTaskEvents(client, taskId, { signal }),
    enabled: taskId !== '',
    retry: false,
    refetchInterval: () => {
      const d = detailQ.data
      return d && !isTerminalTaskState(d.state) ? 3000 : false
    },
  })

  const detail = detailQ.data
  const nonTerminal = detail !== undefined && !isTerminalTaskState(detail.state)
  const notFound =
    detailQ.error instanceof ApiError && (detailQ.error.code === 'not_found' || detailQ.error.code === 'forbidden')

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: taskDetailKey(taskId) })
    void qc.invalidateQueries({ queryKey: taskEventsKey(taskId) })
    void qc.invalidateQueries({ queryKey: TASK_LIST_KEY })
  }
  const cancel = () =>
    void run(async () => {
      await cancelAgentTask(client, taskId, idem())
      void message.success(t('personalAssistant.tasks.cancelDone'))
      refresh()
    })

  const header = (
    <PageHeader
      title={t('personalAssistant.detail.heading')}
      actions={
        <Space wrap size={tokens.space[2]}>
          <Link to="/assistant/tasks">
            <Button data-action="task-back">{t('personalAssistant.detail.back')}</Button>
          </Link>
          {nonTerminal && (
            <Popconfirm
              title={t('personalAssistant.tasks.cancelConfirm')}
              description={t('personalAssistant.tasks.cancelConfirmDesc')}
              okButtonProps={{ danger: true }}
              okText={t('personalAssistant.tasks.cancel')}
              onConfirm={cancel}
              disabled={busy}
            >
              <Button danger data-action="task-cancel" loading={busy} disabled={busy}>
                {t('personalAssistant.tasks.cancel')}
              </Button>
            </Popconfirm>
          )}
        </Space>
      }
    />
  )

  if (detailQ.isError && detailQ.data === undefined) {
    return (
      <div data-zk="assistant-task-page">
        {header}
        <Card>
          {notFound ? (
            <EmptyState
              illustration="inbox"
              title={t('personalAssistant.detail.notFoundTitle')}
              description={t('personalAssistant.detail.notFoundHint')}
              action={
                <Link to="/assistant/tasks" style={{ color: 'inherit' }}>
                  <Button type="link" data-action="task-back-to-list">
                    {t('personalAssistant.detail.back')}
                  </Button>
                </Link>
              }
            />
          ) : (
            <ErrorState
              error={detailQ.error}
              onRetry={() => {
                void detailQ.refetch()
                void eventsQ.refetch()
              }}
            />
          )}
        </Card>
      </div>
    )
  }

  return (
    <div data-zk="assistant-task-page">
      {header}
      <Card>
        {detailQ.isPending || !detail ? (
          <Skeleton active paragraph={{ rows: 10 }} />
        ) : (
          <TaskDetailView
            detail={detail}
            events={eventsQ.data?.events ?? []}
            eventsError={eventsQ.isError && eventsQ.data === undefined ? eventsQ.error : undefined}
            eventsLoading={eventsQ.isPending}
            onAnswerSubmitted={refresh}
            onResumed={refresh}
          />
        )}
      </Card>
    </div>
  )
}
