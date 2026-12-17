import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { type AgentTaskItem, ApiError, cancelAgentTask, listAgentTasks } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, PageHeader, RowActions, StatusTag, tokens } from '@zeokeel/ui'
import { Button, Card, Segmented, Skeleton, Table, Tooltip } from 'antd'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { TaskStateTag } from './PersonalAssistantTaskParts.tsx'
import {
  isTerminalTaskState,
  type OriginKey,
  originKey,
  TASK_LIST_KEY,
  TASK_LIST_LIMIT,
  taskListKey,
} from './personalAssistant.ts'

type TaskFilter = 'all' | 'active' | 'waiting' | 'ended'
const FILTERS: TaskFilter[] = ['all', 'active', 'waiting', 'ended']
const WAITING_STATES = new Set(['waiting_user', 'waiting_approval', 'blocked'])

/** 状态筛选（B9：页头的主操作是筛选，不是 "去助理工作台"）。 */
export function matchTaskFilter(f: TaskFilter, state: string): boolean {
  if (f === 'all') return true
  if (f === 'ended') return isTerminalTaskState(state)
  if (f === 'waiting') return WAITING_STATES.has(state)
  return !isTerminalTaskState(state) && !WAITING_STATES.has(state)
}

const isExternal = (origin: string): boolean => (originKey(origin) as OriginKey) === 'autonomous'

/** /assistant/tasks：我的任务列表（最近任务、状态、来源、时间；点击进入详情/事件；非终态可取消）。 */
export function PersonalAssistantTasksPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const dt = useDateTime()
  const { busy, run, message } = useAction()

  const q = useInfiniteQuery({
    queryKey: taskListKey(TASK_LIST_LIMIT),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) => listAgentTasks(client, { limit: TASK_LIST_LIMIT, cursor: pageParam, signal }),
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const all = q.data?.pages.flatMap((p) => p.items) ?? []
  const [filter, setFilter] = useState<TaskFilter>('all')
  const items = all.filter((x) => matchTaskFilter(filter, x.state))

  const cancel = (task: AgentTaskItem) =>
    void run(async () => {
      try {
        await cancelAgentTask(client, task.id, idem())
        void message.success(t('personalAssistant.tasks.cancelDone'))
        await qc.invalidateQueries({ queryKey: TASK_LIST_KEY })
      } catch (e) {
        if (e instanceof ApiError && e.code === 'conflict') {
          void message.error(t('personalAssistant.tasks.cancelFailed'))
          await qc.invalidateQueries({ queryKey: TASK_LIST_KEY })
          return
        }
        throw e
      }
    })

  return (
    <div data-zk="assistant-tasks-page">
      <PageHeader
        title={t('personalAssistant.tasks.listTitle')}
        description={t('personalAssistant.tasks.listSubtitle')}
        actions={
          all.length > 0 && (
            <Segmented<TaskFilter>
              data-zk="tasks-filter"
              aria-label={t('aiShell.tasks.filter.label')}
              value={filter}
              onChange={setFilter}
              options={FILTERS.map((f) => ({ value: f, label: t(`aiShell.tasks.filter.${f}`) }))}
            />
          )
        }
      />
      <Card>
        {q.isError && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending ? (
          <Skeleton active paragraph={{ rows: 6 }} />
        ) : all.length === 0 ? (
          <EmptyState
            illustration="inbox"
            title={t('personalAssistant.tasks.emptyTitle')}
            description={t('personalAssistant.tasks.emptyHint')}
            action={
              <Link to="/assistant" data-action="tasks-empty-go" tabIndex={-1}>
                <Button type="primary">{t('assistantWorkbench.newChat')}</Button>
              </Link>
            }
          />
        ) : items.length === 0 ? (
          <EmptyState size="inline" illustration="search" title={t('aiShell.tasks.filterEmpty')} />
        ) : (
          <>
            <Table<AgentTaskItem>
              rowKey="id"
              dataSource={items}
              pagination={false}
              scroll={{ x: 860 }}
              columns={[
                {
                  title: t('personalAssistant.tasks.colGoal'),
                  key: 'goal',
                  render: (_: unknown, task: AgentTaskItem) => (
                    <span
                      style={{ display: 'inline-flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}
                    >
                      <Link
                        to={`/assistant/tasks/${encodeURIComponent(task.id)}`}
                        data-action="task-open-link"
                        className="zk-quiet-link"
                        style={{ overflowWrap: 'anywhere' }}
                      >
                        {task.goal}
                      </Link>
                      {isExternal(task.origin) && (
                        <Tooltip title={t('aiShell.tasks.externalHint')}>
                          <StatusTag tone="warning" data-zk="task-origin" tabIndex={0}>
                            {t('aiShell.tasks.external')}
                          </StatusTag>
                        </Tooltip>
                      )}
                    </span>
                  ),
                },
                {
                  title: t('personalAssistant.tasks.colState'),
                  key: 'state',
                  width: 160,
                  render: (_: unknown, task: AgentTaskItem) => <TaskStateTag state={task.state} />,
                },
                {
                  title: t('personalAssistant.tasks.colUpdated'),
                  key: 'updated',
                  width: 170,
                  render: (_: unknown, task: AgentTaskItem) => dt(task.updatedAt),
                },
                {
                  title: t('personalAssistant.tasks.colActions'),
                  key: 'actions',
                  width: 130,
                  render: (_: unknown, task: AgentTaskItem) => {
                    const nonTerminal = !isTerminalTaskState(task.state)
                    return (
                      <RowActions
                        inline={1}
                        actions={[
                          {
                            key: 'open',
                            label: t('personalAssistant.tasks.open'),
                            action: 'task-detail',
                            onClick: () => navigate(`/assistant/tasks/${encodeURIComponent(task.id)}`),
                          },
                          ...(nonTerminal
                            ? [
                                {
                                  key: 'cancel',
                                  label: t('personalAssistant.tasks.cancel'),
                                  action: 'task-cancel',
                                  danger: true,
                                  disabled: busy,
                                  confirm: {
                                    title: t('personalAssistant.tasks.cancelConfirm'),
                                    description: t('personalAssistant.tasks.cancelConfirmDesc'),
                                  },
                                  onClick: () => cancel(task),
                                },
                              ]
                            : []),
                        ]}
                      />
                    )
                  },
                },
              ]}
            />
            {q.hasNextPage && (
              <div style={{ marginTop: tokens.space[3] }}>
                <Button
                  data-action="tasks-load-more"
                  loading={q.isFetchingNextPage}
                  onClick={() => void q.fetchNextPage()}
                >
                  {t('personalAssistant.tasks.loadMore')}
                </Button>
              </div>
            )}
          </>
        )}
      </Card>
    </div>
  )
}
