// 任务详情里的子任务列表（多智能体，ADR-469）：主助理派出的只读子任务的标题、状态与结论；
// 以及派出的后台任务、后台命令、定时等待与操作授权（TaskRelations，ADR-473、476、481）。
import { useQueryClient } from '@tanstack/react-query'
import { type AgentSubtask, type AgentTaskDetail, revokeAgentGrant } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ConfirmButton, cssVar, StatusTag, type StatusTone, tokens } from '@zeokeel/ui'
import { Alert } from 'antd'
import { Link } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { TaskStateTag } from './PersonalAssistantTaskParts.tsx'
import { isTerminalTaskState, taskDetailKey } from './personalAssistant.ts'

export function TaskSubtasks({ subtasks }: { subtasks: readonly AgentSubtask[] | undefined }) {
  const { t } = useTranslation()
  if (!subtasks || subtasks.length === 0) return null
  return (
    <div data-zk="task-subtasks" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      <div
        style={{
          fontSize: tokens.font.size.base,
          fontWeight: tokens.font.weight.semibold,
          color: cssVar('color.text'),
        }}
      >
        {t('personalAssistant.detail.subtasksTitle', { count: subtasks.length })}
      </div>
      {subtasks.map((s) => (
        <div
          key={s.id}
          data-zk="task-subtask"
          style={{
            border: `solid ${cssVar('color.border')}`,
            borderWidth: 1,
            borderRadius: tokens.radius.card,
            padding: tokens.space[3],
            display: 'flex',
            flexDirection: 'column',
            gap: tokens.space[1],
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
            <span style={{ fontWeight: tokens.font.weight.medium }}>{s.title}</span>
            <TaskStateTag state={s.state} />
          </div>
          {s.summary && <div style={{ whiteSpace: 'pre-wrap', color: cssVar('color.textSecondary') }}>{s.summary}</div>}
        </div>
      ))}
    </div>
  )
}

const sectionTitle = {
  fontSize: tokens.font.size.base,
  fontWeight: tokens.font.weight.semibold,
  color: cssVar('color.text'),
} as const

const SHELL_STATUS_TONE: Record<string, StatusTone> = {
  running: 'processing',
  done: 'success',
  killed: 'warning',
  lost: 'error',
}

/**
 * 任务卡的派出关系（spawn_task）、后台命令（shell_exec）、定时等待（wait_until）与操作授权（ADR-473、476、481）。
 * 纯展示：onRevoke 给出时，员工指令任务的有效授权旁显示 "撤销授权"。都没有时不渲染。
 */
export function TaskRelations({
  detail,
  onRevoke,
  revoking,
}: {
  detail: AgentTaskDetail
  onRevoke?: () => Promise<void>
  revoking?: boolean
}) {
  const { t } = useTranslation()
  const dt = useDateTime()
  const spawned = detail.spawnedTasks ?? []
  const jobs = detail.shellJobs ?? []
  const waitId = detail.state === 'waiting_external' ? detail.waitingFor?.id : undefined
  const timerAt = waitId === 'timer' ? detail.waitingFor?.expiresAt : undefined
  const shellWait = waitId?.startsWith('shell:') === true
  const grant = detail.grant
  const terminal = isTerminalTaskState(detail.state)
  if (!detail.spawnedBy && spawned.length === 0 && jobs.length === 0 && !timerAt && !shellWait && !grant) return null
  return (
    <div data-zk="task-relations" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      {timerAt && (
        <Alert type="info" showIcon data-zk="task-timer-wait" title={t('taskCard.timerWait', { at: dt(timerAt) })} />
      )}
      {shellWait && <Alert type="info" showIcon data-zk="task-shell-wait" title={t('taskCard.shellWait')} />}
      {detail.spawnedBy && (
        <div data-zk="task-spawned-by" style={{ color: cssVar('color.textSecondary') }}>
          {t('taskCard.spawnedBy')} ·{' '}
          <Link to={`/assistant/tasks/${encodeURIComponent(detail.spawnedBy)}`}>{t('taskCard.openParent')}</Link>
        </div>
      )}
      {spawned.length > 0 && (
        <div data-zk="task-spawned" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
          <div style={sectionTitle}>{t('taskCard.spawnedTitle', { count: spawned.length })}</div>
          {spawned.map((s) => (
            <div key={s.id} style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
              <Link to={`/assistant/tasks/${encodeURIComponent(s.id)}`}>{s.title}</Link>
              <TaskStateTag state={s.state} />
            </div>
          ))}
        </div>
      )}
      {jobs.length > 0 && (
        <div data-zk="task-shell-jobs" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
          <div style={sectionTitle}>{t('taskCard.shellTitle', { count: jobs.length })}</div>
          {jobs.map((j) => (
            <div
              key={j.execId}
              data-zk="task-shell-job"
              data-status={j.status}
              style={{
                border: `solid ${cssVar('color.border')}`,
                borderWidth: 1,
                borderRadius: tokens.radius.card,
                padding: tokens.space[3],
                display: 'flex',
                flexDirection: 'column',
                gap: tokens.space[1],
                minWidth: 0,
              }}
            >
              <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
                <StatusTag
                  tone={SHELL_STATUS_TONE[j.status] ?? 'neutral'}
                  label={
                    j.status === 'running' || j.status === 'done' || j.status === 'killed' || j.status === 'lost'
                      ? t(`taskCard.shellStatus.${j.status}`)
                      : j.status
                  }
                />
                {j.description && <span style={{ fontWeight: tokens.font.weight.medium }}>{j.description}</span>}
                {j.wait && j.status === 'running' && (
                  <span style={{ color: cssVar('color.textTertiary') }}>{t('taskCard.shellWaitBadge')}</span>
                )}
              </div>
              <code style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-all', color: cssVar('color.textSecondary') }}>
                {j.command}
              </code>
              <span style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
                {t('taskCard.shellStarted', { at: dt(j.startedAt) })} ·{' '}
                {j.endedAt
                  ? t('taskCard.shellEnded', { at: dt(j.endedAt) })
                  : t('taskCard.shellDeadline', { at: dt(j.deadlineAt) })}
              </span>
            </div>
          ))}
        </div>
      )}
      {grant && (
        <div data-zk="task-grant" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
          <div style={sectionTitle}>{t('taskCard.grantTitle')}</div>
          {grant.active ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
              <span style={{ color: cssVar('color.textSecondary') }}>
                {t('taskCard.grantActive', { at: dt(grant.expiresAt) })}
              </span>
              {onRevoke && !terminal && (
                <ConfirmButton
                  data-action="task-grant-revoke"
                  loading={revoking === true}
                  disabled={revoking === true}
                  confirm={{ title: t('taskCard.revokeConfirmTitle'), description: t('taskCard.revokeConfirmDesc') }}
                  onConfirm={onRevoke}
                >
                  {t('taskCard.revoke')}
                </ConfirmButton>
              )}
            </div>
          ) : (
            <span data-zk="task-grant-revoked" style={{ color: cssVar('color.textSecondary') }}>
              {grant.revokedAt ? t('taskCard.grantRevoked') : t('taskCard.grantExpired')}
            </span>
          )}
        </div>
      )}
    </div>
  )
}

/** 任务卡上的 TaskRelations：撤销授权（platform.agent.grant.revoke）后刷新任务详情。 */
export function TaskRelationsCard({ detail }: { detail: AgentTaskDetail }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const revoke = async () => {
    await run(async () => {
      await revokeAgentGrant(client, detail.id, idem())
      void message.success(t('taskCard.revokeDone'))
      await qc.invalidateQueries({ queryKey: taskDetailKey(detail.id) })
    })
  }
  return <TaskRelations detail={detail} onRevoke={revoke} revoking={busy} />
}
