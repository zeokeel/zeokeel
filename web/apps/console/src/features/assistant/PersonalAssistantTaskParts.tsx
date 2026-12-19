import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type AgentTaskDetail,
  type AgentTaskEvent,
  type AgentTaskTurn,
  cancelAgentTask,
  getAgentTask,
  getAgentTaskEvents,
  resumeAgentTask,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ConfirmButton, cssVar, EmptyState, ErrorState, errorText, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Drawer, Skeleton, Table, Typography } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { formatBytes } from '../../shared/bytes.ts'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { AnswerCard } from './AssistantAnswerCard.tsx'
import { ProcessFilesFold } from './ProcessFilesFold.tsx'
import {
  type AssistantQuestion,
  artifactDisplayName,
  buildTaskTimeline,
  buildTimelineFromTurns,
  durationUnits,
  isTerminalTaskState,
  parseArtifacts,
  parseQuestions,
  type ResumeErrorInfo,
  resumeErrorInfo,
  TASK_LIST_KEY,
  type TimelineItem,
  taskDetailKey,
  taskDurationMs,
  taskEventsKey,
  taskStateKey,
  taskStateTone,
} from './personalAssistant.ts'
import { TaskStepTimeline, taskStepCount } from './TaskStepTimeline.tsx'
import { TaskRelationsCard, TaskSubtasks } from './TaskSubtasks.tsx'
import { FileCard, PendingEffects, useFileActions, useTaskFiles } from './ThreadView.tsx'

export function TaskStateTag({ state }: { state: string | undefined }) {
  const { t } = useTranslation()
  return (
    <StatusTag tone={taskStateTone(state)} data-zk="task-state" data-state={taskStateKey(state)}>
      {t(`personalAssistant.tasks.state.${taskStateKey(state)}`)}
    </StatusTag>
  )
}

/** 从事件快照中取最近一次 waiting_approval 的 waitingFor.type（task.get 不暴露 waiting_for，只能从事件推导）。 */
/** 最近一次进入等待时的 waitingFor（类型 + 确认 ID，用于直接跳到确认页）。 */
export function latestWaiting(
  events: readonly AgentTaskEvent[],
): { type: 'approval' | 'confirmation'; id?: string } | undefined {
  for (let i = events.length - 1; i >= 0; i--) {
    const e = events[i]
    if (e?.type !== 'state_change') continue
    const w = (e.payload as { waitingFor?: { type?: unknown; id?: unknown } } | undefined)?.waitingFor
    if (w && (w.type === 'approval' || w.type === 'confirmation')) {
      return { type: w.type, ...(typeof w.id === 'string' && w.id ? { id: w.id } : {}) }
    }
  }
  const type = latestWaitingType(events)
  return type ? { type } : undefined
}

export function latestWaitingType(events: readonly AgentTaskEvent[]): 'approval' | 'confirmation' | undefined {
  for (let i = events.length - 1; i >= 0; i--) {
    const ev = events[i]
    if (ev?.type !== 'state_change' || ev.payload?.to !== 'waiting_approval') continue
    const wf = ev.payload.waitingFor
    if (wf && typeof wf === 'object' && !Array.isArray(wf)) {
      const type = (wf as Record<string, unknown>).type
      if (type === 'approval' || type === 'confirmation') return type
    }
    return undefined
  }
  return undefined
}

/** 从事件快照中取最近一次 ask_user 的 questions（tool_result.payload.questions）。 */
export function pendingQuestions(
  events: readonly AgentTaskEvent[],
): { callId?: string; questions: AssistantQuestion[] } | undefined {
  for (let i = events.length - 1; i >= 0; i--) {
    const ev = events[i]
    if (ev?.type !== 'tool_result') continue
    const questions = parseQuestions(ev.payload?.questions)
    if (questions.length === 0) continue
    return {
      questions,
      ...(typeof ev.payload.callId === 'string' ? { callId: ev.payload.callId } : {}),
    }
  }
  return undefined
}

/** 时间线：业务动作行（时间 + 状态色 + 业务文案 + 可选业务细节）；优先事件流，失败时用回合摘要兜底。 */
export function TaskTimeline({
  events,
  turns,
  eventsError,
  loading,
  taskState,
}: {
  events: readonly AgentTaskEvent[]
  turns: readonly AgentTaskTurn[]
  eventsError?: unknown
  loading?: boolean
  taskState?: string
}) {
  const { t } = useTranslation()
  const dt = useDateTime({ seconds: true })
  if (loading) return <Skeleton active paragraph={{ rows: 4 }} />
  // 业务化时间线（ADR-330）：有事件时重放为计划卡 + 步骤列表；读取失败或没有事件时用回合摘要兜底
  if (events.length > 0 && eventsError === undefined) {
    return (
      <div data-zk="task-timeline">
        <TaskStepTimeline events={events} {...(taskState ? { taskState } : {})} />
      </div>
    )
  }
  let items: TimelineItem[] = events.length > 0 ? buildTaskTimeline(events) : buildTimelineFromTurns(turns)
  if (eventsError !== undefined && events.length === 0) {
    items = buildTimelineFromTurns(turns)
  }
  return (
    <div data-zk="task-timeline" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      {eventsError !== undefined && (
        <Alert
          type="warning"
          showIcon
          data-zk="task-timeline-fallback"
          title={t('personalAssistant.detail.timelineEventsError')}
        />
      )}
      {items.length === 0 ? (
        <Typography.Text type="secondary">{t('personalAssistant.detail.timelineEmpty')}</Typography.Text>
      ) : (
        items.map((item) => {
          const label = t(item.labelKey, item.params ?? {})
          const detail = item.detail ?? (item.detailKey ? t(item.detailKey) : undefined)
          return (
            <div
              key={item.id}
              data-zk="timeline-item"
              data-kind={item.labelKey}
              style={{ display: 'flex', gap: tokens.space[3], alignItems: 'flex-start' }}
            >
              <span
                style={{
                  flex: '0 0 auto',
                  minWidth: 92,
                  color: cssVar('color.textTertiary'),
                  fontSize: tokens.font.size.xs,
                  fontVariantNumeric: 'tabular-nums',
                }}
              >
                {dt(item.at)}
              </span>
              <div
                style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: tokens.space[2], minWidth: 0 }}
              >
                <StatusTag tone={item.tone}>{label}</StatusTag>
                {detail && (
                  <span
                    style={{
                      color: cssVar('color.textSecondary'),
                      fontSize: tokens.font.size.xs,
                      overflowWrap: 'anywhere',
                    }}
                  >
                    {detail}
                  </span>
                )}
              </div>
            </div>
          )
        })
      )}
    </div>
  )
}

/**
 * 产出物：优先显示 platform.assistant.file.list（按任务）给出的文件，可下载 / 预览；
 * 读取不到时回退为任务声明的产出物（名称 + 大小，不显示校验值等内部字段）。
 */
export function TaskArtifacts({
  taskId,
  artifacts,
}: {
  taskId?: string | undefined
  artifacts: AgentTaskDetail['artifacts']
}) {
  const { t } = useTranslation()
  const files = useTaskFiles(taskId ?? '', taskId !== undefined)
  const actions = useFileActions()
  const items = files.data?.items ?? []
  const views = parseArtifacts(artifacts)
  return (
    <div data-zk="task-artifacts" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      {items.length > 0 || files.data?.hiddenCount ? (
        <>
          {items.map((f) => (
            <FileCard key={f.path} file={f} actions={actions} canRead={files.data?.workspace.available === true} />
          ))}
          {/* 助理过程文件折叠成一行（ADR-362） */}
          <ProcessFilesFold
            taskId={taskId ?? ''}
            count={files.data?.hiddenCount}
            renderFile={(f) => (
              <FileCard key={f.path} file={f} actions={actions} canRead={files.data?.workspace.available === true} />
            )}
          />
        </>
      ) : views.length === 0 ? (
        <EmptyState
          size="inline"
          illustration="inbox"
          title={t('personalAssistant.detail.artifactsEmptyTitle')}
          description={t('personalAssistant.detail.artifactsEmptyHint')}
        />
      ) : (
        views.map((a) => (
          <div
            key={a.key}
            data-zk="artifact-row"
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'baseline',
              gap: tokens.space[2],
              padding: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
              borderRadius: tokens.radius.control,
              border: `solid ${cssVar('color.split')}`,
              borderWidth: 1,
              background: cssVar('color.bgLayout'),
            }}
          >
            <span style={{ color: cssVar('color.text') }}>
              {artifactDisplayName(a) ?? t('personalAssistant.detail.artifactFallback')}
            </span>
            {a.bytes !== undefined && (
              <span style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
                {formatBytes(a.bytes)}
              </span>
            )}
          </div>
        ))
      )}
      {actions.modal}
    </div>
  )
}

/** 技术详情（折叠）：标识、回合摘要、出网流量；首屏不展示原始 ID 与 JSON。 */
export function TaskTechnical({ detail }: { detail: AgentTaskDetail }) {
  const { t } = useTranslation()
  const dt = useDateTime()
  const turns = detail.turns ?? []
  const egress = detail.egress ?? []
  return (
    <details
      data-zk="task-technical"
      style={{ borderTop: `solid ${cssVar('color.split')}`, borderTopWidth: 1, paddingTop: tokens.space[3] }}
    >
      <summary
        style={{
          cursor: 'pointer',
          color: cssVar('color.textSecondary'),
          fontSize: tokens.font.size.base,
          fontWeight: tokens.font.weight.medium,
        }}
      >
        {t('personalAssistant.detail.technicalTitle')}
      </summary>
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4], marginTop: tokens.space[3] }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[4] }}>
          <div>
            <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
              {t('personalAssistant.detail.technicalTaskId')}
            </div>
            <div
              style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs, overflowWrap: 'anywhere' }}
            >
              {detail.id}
            </div>
          </div>
          <div>
            <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
              {t('personalAssistant.detail.technicalConversationId')}
            </div>
            <div
              style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs, overflowWrap: 'anywhere' }}
            >
              {detail.conversationId}
            </div>
          </div>
          <div>
            <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
              {t('personalAssistant.detail.technicalOrigin')}
            </div>
            <div style={{ fontSize: tokens.font.size.xs }}>
              {t(
                `personalAssistant.tasks.origin.${detail.origin === 'user_directive' || detail.origin === 'autonomous' ? detail.origin : 'other'}`,
              )}
            </div>
          </div>
        </div>
        {turns.length === 0 && egress.length === 0 ? (
          <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
            {t('personalAssistant.detail.technicalEmpty')}
          </Typography.Text>
        ) : (
          <>
            {turns.length > 0 && (
              <div>
                <div
                  style={{
                    fontSize: tokens.font.size.xs,
                    color: cssVar('color.textSecondary'),
                    marginBottom: tokens.space[2],
                  }}
                >
                  {t('personalAssistant.detail.technicalTurns')}
                </div>
                <Table<AgentTaskTurn>
                  rowKey="seq"
                  size="small"
                  pagination={false}
                  dataSource={turns}
                  scroll={{ x: 420 }}
                  columns={[
                    { title: t('personalAssistant.detail.colSeq'), dataIndex: 'seq', width: 70 },
                    { title: t('personalAssistant.detail.colTurnState'), dataIndex: 'state', width: 100 },
                    {
                      title: t('personalAssistant.detail.colStarted'),
                      key: 'started',
                      render: (_: unknown, r: AgentTaskTurn) => dt(r.startedAt),
                    },
                    {
                      title: t('personalAssistant.detail.colEnded'),
                      key: 'ended',
                      render: (_: unknown, r: AgentTaskTurn) => (r.endedAt ? dt(r.endedAt) : '—'),
                    },
                  ]}
                />
              </div>
            )}
            {egress.length > 0 && (
              <div>
                <div
                  style={{
                    fontSize: tokens.font.size.xs,
                    color: cssVar('color.textSecondary'),
                    marginBottom: tokens.space[2],
                  }}
                >
                  {t('personalAssistant.detail.technicalEgress')}
                </div>
                <Table
                  rowKey="host"
                  size="small"
                  pagination={false}
                  dataSource={egress}
                  scroll={{ x: 360 }}
                  columns={[
                    {
                      title: t('personalAssistant.detail.colHost'),
                      dataIndex: 'host',
                      render: (h: string) => (
                        <span style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs }}>{h}</span>
                      ),
                    },
                    {
                      title: t('personalAssistant.detail.colOut'),
                      dataIndex: 'bytesOut',
                      align: 'right',
                      render: (n: number) => formatBytes(n),
                    },
                    {
                      title: t('personalAssistant.detail.colIn'),
                      dataIndex: 'bytesIn',
                      align: 'right',
                      render: (n: number) => formatBytes(n),
                    },
                  ]}
                />
              </div>
            )}
          </>
        )}
      </div>
    </details>
  )
}

/** 继续任务失败提示：conflict 展示后端业务 message + “可取消后重新发起”提示；其他错误经 errorText 归类。 */
export function ResumeErrorAlert({ error }: { error: ResumeErrorInfo }) {
  const { t } = useTranslation()
  if (error.kind === 'conflict') {
    return (
      <Alert
        type="error"
        showIcon
        data-zk="resume-error"
        data-kind="conflict"
        title={t('personalAssistant.detail.resumeConflictTitle')}
        description={
          <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
            {error.backendMessage && <span data-zk="resume-conflict-message">{error.backendMessage}</span>}
            <span data-zk="resume-conflict-hint">{t('personalAssistant.detail.resumeConflictHint')}</span>
          </div>
        }
      />
    )
  }
  return (
    <Alert
      type="error"
      showIcon
      data-zk="resume-error"
      data-kind="other"
      title={t('personalAssistant.detail.resumeErrorTitle')}
      description={errorText(t, error.error)}
    />
  )
}

/**
 * 任务详情五段（业务化）：头部（目标/状态/耗时/工作量）→ 时间线 → 产出物 → 技术详情（折叠）。
 * waiting_user 时在详情内展示回答卡；等待确认时直接链接到该确认，审批链接到待办；阻塞只有一张卡。
 */
export function TaskDetailView({
  detail,
  events,
  eventsError,
  eventsLoading,
  onAnswerSubmitted,
  onResumed,
}: {
  detail: AgentTaskDetail
  events: readonly AgentTaskEvent[]
  eventsError?: unknown
  eventsLoading?: boolean
  onAnswerSubmitted?: () => void
  onResumed?: () => void
}) {
  const { t } = useTranslation()
  const dt = useDateTime()
  const client = useApiClient()
  const { message } = App.useApp()
  const [resuming, setResuming] = useState(false)
  const [resumeError, setResumeError] = useState<ResumeErrorInfo | null>(null)
  const stateKey = taskStateKey(detail.state)
  const waiting = latestWaiting(events)
  const question = stateKey === 'waiting_user' ? pendingQuestions(events) : undefined
  const duration = durationUnits(taskDurationMs(detail))
  const durationText = t(`personalAssistant.detail.durationUnits.${duration.unit}`, { value: duration.value })
  const reasonKey = detail.error?.reason
  const reasonText =
    reasonKey === 'model_unavailable' ||
    reasonKey === 'model_error' ||
    reasonKey === 'budget_exhausted' ||
    reasonKey === 'timeout' ||
    reasonKey === 'incomplete_effect'
      ? t(`personalAssistant.taskReason.${reasonKey}`)
      : t('personalAssistant.taskReason.other')
  const errorTextValue = detail.error?.message?.trim() || reasonText
  const incompleteEffect = stateKey === 'blocked' && detail.error?.reason === 'incomplete_effect'

  // 继续已阻塞任务：仅 blocked 可继续；acknowledgeEffects=true 表示用户已确认“已记录的副作用结果无误、可安全重放”（B2）。
  const resume = async () => {
    setResumeError(null)
    setResuming(true)
    try {
      await resumeAgentTask(client, detail.id, { acknowledgeEffects: true, ...idem() })
      void message.success(t('personalAssistant.detail.resumeDone'))
      onResumed?.()
    } catch (e) {
      setResumeError(resumeErrorInfo(e))
    } finally {
      setResuming(false)
    }
  }

  const meta = (label: string, value: string, zk?: string) => (
    <div data-zk={zk}>
      <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>{label}</div>
      <div
        style={{
          marginTop: tokens.space[1],
          fontSize: tokens.font.size.base,
          color: cssVar('color.text'),
          overflowWrap: 'anywhere',
        }}
      >
        {value}
      </div>
    </div>
  )

  return (
    <div data-zk="task-detail" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[5] }}>
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: tokens.space[2] }}>
          <span
            data-zk="task-goal"
            style={{
              fontSize: tokens.font.size.md,
              fontWeight: tokens.font.weight.semibold,
              color: cssVar('color.text'),
              overflowWrap: 'anywhere',
            }}
          >
            {detail.goal}
          </span>
          <TaskStateTag state={detail.state} />
        </div>
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            gap: `${px(tokens.space[3])} ${px(tokens.space[6])}`,
            padding: tokens.space[3],
            borderRadius: tokens.radius.control,
            border: `solid ${cssVar('color.border')}`,
            borderWidth: 1,
            background: cssVar('color.bgLayout'),
          }}
        >
          {meta(t('personalAssistant.detail.duration'), durationText, 'task-duration')}
          {meta(t('assistantSteps.detail.turns'), String(detail.turns?.length ?? 0), 'task-turn-count')}
          {events.length > 0 &&
            meta(t('assistantSteps.detail.steps'), String(taskStepCount(events)), 'task-step-count')}
          {meta(t('personalAssistant.detail.created'), dt(detail.createdAt))}
          {meta(t('personalAssistant.detail.updated'), dt(detail.updatedAt))}
          {meta(
            t('personalAssistant.detail.technicalOrigin'),
            t(
              `personalAssistant.tasks.origin.${detail.origin === 'user_directive' || detail.origin === 'autonomous' ? detail.origin : 'other'}`,
            ),
          )}
        </div>
        {detail.error && stateKey !== 'blocked' && (
          <Alert
            type="error"
            showIcon
            data-zk="task-error"
            title={t('personalAssistant.detail.error')}
            description={errorTextValue}
          />
        )}
        {stateKey === 'waiting_approval' && (
          <Alert
            type="warning"
            showIcon
            data-zk="task-waiting"
            data-type={waiting?.type ?? 'other'}
            title={
              waiting?.type === 'confirmation'
                ? t('assistantWorkbench.waiting.confirmTitle')
                : waiting?.type === 'approval'
                  ? t('assistantWorkbench.waiting.approvalTitle')
                  : t('assistantWorkbench.waiting.genericTitle')
            }
            description={
              waiting?.type === 'confirmation'
                ? t('assistantWorkbench.waiting.confirmHint')
                : t('assistantWorkbench.waiting.approvalHint')
            }
            action={
              waiting?.type === 'confirmation' && waiting.id ? (
                <Link to={`/confirm/${encodeURIComponent(waiting.id)}`} data-action="task-go-confirm">
                  {t('assistantWorkbench.waiting.goConfirm')}
                </Link>
              ) : (
                <Link to="/todo" data-action="task-go-todo">
                  {t('assistantWorkbench.waiting.viewTodo')}
                </Link>
              )
            }
          />
        )}
        {stateKey === 'waiting_user' && (
          <Alert
            type="info"
            showIcon
            data-zk="task-waiting-user"
            title={t('personalAssistant.detail.waitingUserHint')}
          />
        )}
        {stateKey === 'blocked' && (
          // 阻塞只用一张卡：标题（是否需要核对）+ 原因 + 处理建议 + 继续（ADR-205，合并原三处提示）
          <Alert
            type="warning"
            showIcon
            data-zk="task-blocked"
            data-reason={detail.error?.reason ?? 'other'}
            title={
              incompleteEffect
                ? t('personalAssistant.detail.incompleteEffectTitle')
                : t('assistantWorkbench.blocked.title')
            }
            description={
              <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
                <span data-zk="task-blocked-reason">{errorTextValue}</span>
                <span data-zk="task-resume-hint" style={{ color: cssVar('color.textSecondary') }}>
                  {incompleteEffect
                    ? t('personalAssistant.detail.incompleteEffectHint')
                    : t('personalAssistant.detail.resumeHint')}
                </span>
                <PendingEffects taskId={detail.id} effects={detail.pendingEffects ?? []} onResolved={onResumed} />
                <div data-zk="task-resume" hidden={(detail.pendingEffects ?? []).length > 0}>
                  <ConfirmButton
                    type="primary"
                    data-action="task-resume"
                    loading={resuming}
                    disabled={resuming}
                    confirm={{
                      title: t('personalAssistant.detail.resumeConfirmTitle'),
                      description: t('personalAssistant.detail.resumeConfirmDesc'),
                      okText: t('personalAssistant.detail.resume'),
                    }}
                    onConfirm={() => void resume()}
                  >
                    {t('personalAssistant.detail.resume')}
                  </ConfirmButton>
                </div>
                {resumeError && <ResumeErrorAlert error={resumeError} />}
              </div>
            }
          />
        )}
        {question && (
          <AnswerCard
            key={question.callId ?? 'question'}
            taskId={detail.id}
            questions={question.questions}
            onAnswered={() => onAnswerSubmitted?.()}
          />
        )}
      </div>

      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
        <div
          style={{
            fontSize: tokens.font.size.base,
            fontWeight: tokens.font.weight.semibold,
            color: cssVar('color.text'),
          }}
        >
          {t('personalAssistant.detail.timelineTitle')}
        </div>
        <TaskTimeline
          events={events}
          turns={detail.turns ?? []}
          eventsError={eventsError}
          loading={eventsLoading}
          taskState={detail.state}
        />
      </div>

      <TaskSubtasks subtasks={detail.subtasks} />

      <TaskRelationsCard detail={detail} />

      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
        <div
          style={{
            fontSize: tokens.font.size.base,
            fontWeight: tokens.font.weight.semibold,
            color: cssVar('color.text'),
          }}
        >
          {t('personalAssistant.detail.artifactsTitle')}
        </div>
        <TaskArtifacts taskId={detail.id} artifacts={detail.artifacts} />
      </div>

      <TaskTechnical detail={detail} />
    </div>
  )
}

/** 任务面板的快速查看抽屉：加载任务详情 + 事件快照时间线，可取消任务，并可跳到完整详情页深链。 */
export function TaskQuickDrawer({ taskId, onClose }: { taskId: string; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const detailQ = useQuery({
    queryKey: taskDetailKey(taskId),
    queryFn: ({ signal }) => getAgentTask(client, taskId, { signal }),
    enabled: taskId !== '',
    retry: false,
  })
  const eventsQ = useQuery({
    queryKey: taskEventsKey(taskId),
    queryFn: ({ signal }) => getAgentTaskEvents(client, taskId, { signal }),
    enabled: taskId !== '',
    retry: false,
    refetchInterval: detailQ.data && !isTerminalTaskState(detailQ.data.state) ? 3000 : false,
  })
  const detail = detailQ.data
  const nonTerminal = detail !== undefined && !isTerminalTaskState(detail.state)
  const blocked = detail?.state === 'blocked'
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

  return (
    <Drawer
      open
      title={t('personalAssistant.tasks.quickTitle')}
      width={720}
      onClose={onClose}
      destroyOnHidden
      footer={
        <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'flex-end', gap: tokens.space[2] }}>
          <Button onClick={onClose}>{t('personalAssistant.tasks.close')}</Button>
          {nonTerminal && (
            <ConfirmButton
              danger
              data-action="task-cancel"
              loading={busy}
              disabled={busy}
              confirm={{
                title: t('personalAssistant.tasks.cancelConfirm'),
                description: t('personalAssistant.tasks.cancelConfirmDesc'),
                okText: t('personalAssistant.tasks.cancel'),
              }}
              onConfirm={cancel}
            >
              {t('personalAssistant.tasks.cancel')}
            </ConfirmButton>
          )}
          <Link to={`/assistant/tasks/${encodeURIComponent(taskId)}`}>
            {/* 阻塞任务时「继续任务」是唯一主按钮；否则「查看完整详情」为主按钮（一屏一主按钮） */}
            <Button type={blocked ? 'default' : 'primary'} data-action="task-open-full">
              {t('personalAssistant.tasks.openFull')}
            </Button>
          </Link>
        </div>
      }
    >
      {detailQ.isPending ? (
        <Skeleton active paragraph={{ rows: 8 }} />
      ) : detailQ.isError && detailQ.data === undefined ? (
        <ErrorState
          error={detailQ.error}
          onRetry={() => {
            void detailQ.refetch()
            void eventsQ.refetch()
          }}
        />
      ) : detail ? (
        <TaskDetailView
          detail={detail}
          events={eventsQ.data?.events ?? []}
          eventsError={eventsQ.isError && eventsQ.data === undefined ? eventsQ.error : undefined}
          eventsLoading={eventsQ.isPending}
          onAnswerSubmitted={refresh}
          onResumed={refresh}
        />
      ) : null}
    </Drawer>
  )
}
