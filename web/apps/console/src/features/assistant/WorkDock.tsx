// 计划、子任务与后台命令不再和回复混在一起（ADR-501）：
// - 输入框上方固定最新任务的计划（WorkDock），默认折叠为一行；
// - 子任务与后台命令放在顶栏右侧的按钮（WorkChip），点开右侧抽屉逐个查看状态、结论与过程（WorkPanel）；
// - 对话里 "派出子任务" 步骤下也列出子任务（SubtaskStepDetail），作为历史记录。

import { RightOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import { type AgentShellJob, type AgentSubtask, type assistantThread, getAgentTask } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { Drawer } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { type ChatEntry, isTerminalTaskState, taskDetailKey } from './personalAssistant.ts'
import { StepIcon } from './StepTimeline.tsx'
import './workDock.css'

type ThreadPlan = assistantThread.ThreadPlan

/** 派出子任务的元工具名（ADR-469）。 */
export const SPAWN_SUBTASKS_TOOL = 'spawn_subtasks'
/** 启动后台命令的工具名（ADR-476）。 */
const SHELL_EXEC_TOOL = 'shell_exec'

const SUBTASK_POLL_MS = 3000

type SubtaskStateKey = 'queued' | 'active' | 'done' | 'failed' | 'cancelled'

function subtaskStateKey(state: string): SubtaskStateKey {
  if (state === 'queued') return 'queued'
  if (state === 'done') return 'done'
  if (state === 'cancelled') return 'cancelled'
  if (state === 'failed' || state === 'blocked') return 'failed'
  return 'active'
}

function stepIconState(k: SubtaskStateKey): 'pending' | 'in_progress' | 'done' | 'error' {
  if (k === 'done') return 'done'
  if (k === 'active') return 'in_progress'
  if (k === 'failed') return 'error'
  return 'pending'
}

function planCounts(plan: ThreadPlan | undefined) {
  const items = plan?.items ?? []
  const done = items.filter((i) => i.status === 'done').length
  const current = items.find((i) => i.status === 'in_progress')?.title
  return { total: items.length, done, current }
}

/** 固定栏跟随对话中最后一个任务：它的计划，以及它是否派出过子任务 / 后台命令（是才去取任务详情）。 */
export function latestDockTask(
  entries: readonly ChatEntry[],
): { taskId: string; plan: ThreadPlan | undefined; spawned: boolean } | undefined {
  const last = entries.at(-1)
  if (!last) return undefined
  const taskId = last.taskId
  let plan: ThreadPlan | undefined
  let spawned = false
  for (const e of entries) {
    if (e.taskId !== taskId) continue
    if (e.kind === 'plan') plan = e.plan
    if (e.kind === 'tool' && (e.capabilityId === SPAWN_SUBTASKS_TOOL || e.capabilityId === SHELL_EXEC_TOOL))
      spawned = true
  }
  return { taskId, plan, spawned }
}

/** 计划栏：默认折叠，一行显示 "计划 · 1/3 已完成 · 当前步骤"；展开后列出全部步骤（超出时滚动）。 */
export function PlanDock({ plan, active }: { plan: ThreadPlan | undefined; active: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const c = planCounts(plan)
  if (!plan || c.total === 0) return null
  return (
    <section className="zk-dock-panel" data-zk="dock-plan" data-done={c.done} data-total={c.total}>
      <button
        type="button"
        className="zk-dock-head"
        data-action="dock-plan-toggle"
        aria-expanded={open}
        title={open ? t('workDock.collapse') : t('workDock.expand')}
        onClick={() => setOpen(!open)}
      >
        <StepIcon state={c.done === c.total ? 'done' : active ? 'in_progress' : 'pending'} />
        <strong>{t('workDock.plan')}</strong>
        <span className="zk-dock-count">{t('workDock.planProgress', { done: c.done, total: c.total })}</span>
        {!open && c.current && <span className="zk-dock-sub">· {c.current}</span>}
        <RightOutlined aria-hidden="true" />
      </button>
      {open && (
        <ul className="zk-dock-list">
          {plan.items.map((it, i) => (
            <li
              // biome-ignore lint/suspicious/noArrayIndexKey: 计划整表替换，按位置对应
              key={i}
              className="zk-dock-item"
              data-item-status={it.status}
            >
              <StepIcon state={it.status === 'in_progress' && !active ? 'pending' : it.status} />
              <span className="zk-dock-text">{it.title}</span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

/** 子任务列表：每个子任务一行，标题、状态、结论（结束后）与 "查看过程"。 */
export function SubtaskList({ subtasks }: { subtasks: readonly AgentSubtask[] }) {
  const { t } = useTranslation()
  if (subtasks.length === 0) return null
  return (
    <ul className="zk-dock-list zk-subtask-list" data-zk="chat-subtasks">
      {subtasks.map((s) => {
        const k = subtaskStateKey(s.state)
        return (
          <li key={s.id} className="zk-subtask" data-zk="chat-subtask" data-state={k}>
            <div className="zk-dock-item">
              <StepIcon state={stepIconState(k)} />
              <span className="zk-dock-text">{s.title}</span>
              <span className="zk-dock-count">{t(`workDock.state.${k}`)}</span>
              <Link className="zk-subtask-link" to={`/assistant/tasks/${encodeURIComponent(s.id)}`}>
                {t('workDock.openTask')}
              </Link>
            </div>
            {s.summary && <div className="zk-subtask-summary">{s.summary}</div>}
          </li>
        )
      })}
    </ul>
  )
}

function JobList({ jobs }: { jobs: readonly AgentShellJob[] }) {
  if (jobs.length === 0) return null
  return (
    <ul className="zk-dock-list" data-zk="dock-jobs">
      {jobs.map((j) => (
        <li key={j.execId} className="zk-dock-item" data-state={j.status}>
          <StepIcon state={j.status === 'running' ? 'in_progress' : j.status === 'done' ? 'done' : 'error'} />
          <code className="zk-dock-text">{j.description || j.command}</code>
        </li>
      ))}
    </ul>
  )
}

function workCounts(subtasks: readonly AgentSubtask[], jobs: readonly AgentShellJob[]) {
  const activeSubs = subtasks.filter((s) => !settledSubtask(s)).length
  const activeJobs = jobs.filter((j) => j.status === 'running').length
  return { active: activeSubs + activeJobs }
}

/** 顶栏右侧的后台工作按钮文字："子任务 2 · 后台命令 1"。 */
function useWorkLabel(subtasks: readonly AgentSubtask[], jobs: readonly AgentShellJob[]): string {
  const { t } = useTranslation()
  const parts: string[] = []
  if (subtasks.length > 0) parts.push(t('workDock.subtasks', { count: subtasks.length }))
  if (jobs.length > 0) parts.push(t('workDock.jobs', { count: jobs.length }))
  return parts.join(' · ')
}

/**
 * 子任务与后台命令面板（顶栏按钮点开的右侧抽屉内容，纯展示）：子任务逐个显示状态、结论与 "查看过程"，后台命令显示说明与状态。
 */
export function WorkPanel({ subtasks, jobs }: { subtasks: readonly AgentSubtask[]; jobs: readonly AgentShellJob[] }) {
  const { t } = useTranslation()
  if (subtasks.length === 0 && jobs.length === 0) return null
  return (
    <div className="zk-work-panel" data-zk="work-panel">
      {subtasks.length > 0 && (
        <section>
          <h3 className="zk-work-section">{t('workDock.subtasks', { count: subtasks.length })}</h3>
          <SubtaskList subtasks={subtasks} />
        </section>
      )}
      {jobs.length > 0 && (
        <section>
          <h3 className="zk-work-section">{t('workDock.jobs', { count: jobs.length })}</h3>
          <JobList jobs={jobs} />
        </section>
      )}
    </div>
  )
}

/** 顶栏按钮（纯展示）："子任务 2 · 1 进行中"，进行中时转圈；没有子任务与后台命令时不渲染。 */
export function WorkChip({
  subtasks,
  jobs,
  onOpen,
}: {
  subtasks: readonly AgentSubtask[]
  jobs: readonly AgentShellJob[]
  onOpen: () => void
}) {
  const { t } = useTranslation()
  const label = useWorkLabel(subtasks, jobs)
  if (subtasks.length === 0 && jobs.length === 0) return null
  const { active } = workCounts(subtasks, jobs)
  return (
    <button
      type="button"
      className="zk-work-chip"
      data-action="assistant-open-work"
      data-active={active}
      aria-haspopup="dialog"
      onClick={onOpen}
    >
      <StepIcon state={active > 0 ? 'in_progress' : 'done'} />
      <span>{label}</span>
      {active > 0 && <span className="zk-dock-count">{t('workDock.activeCount', { count: active })}</span>}
    </button>
  )
}

/** 输入框上方的固定栏：只放最新任务的计划（ADR-501）。 */
export function WorkDock({ plan, active }: { plan: ThreadPlan | undefined; active: boolean }) {
  if ((plan?.items.length ?? 0) === 0) return null
  return (
    <div className="zk-work-dock" data-zk="work-dock">
      <PlanDock plan={plan} active={active} />
    </div>
  )
}

function settledSubtask(s: AgentSubtask): boolean {
  return subtaskStateKey(s.state) !== 'active' && s.state !== 'queued'
}

/** 任务的子任务与后台命令（platform.agent.task.get）：有未结束的子任务 / 命令或任务进行中时每 3 秒刷新。 */
export function useTaskWork(taskId: string | undefined, enabled: boolean) {
  const client = useApiClient()
  const q = useQuery({
    queryKey: taskDetailKey(taskId ?? ''),
    queryFn: ({ signal }) => getAgentTask(client, taskId ?? '', { signal }),
    enabled: enabled && !!taskId,
    refetchInterval: (query) => {
      const d = query.state.data
      if (!d) return false
      const busy =
        !isTerminalTaskState(d.state) ||
        (d.subtasks ?? []).some((s) => !settledSubtask(s)) ||
        (d.shellJobs ?? []).some((j) => j.status === 'running')
      return busy ? SUBTASK_POLL_MS : false
    },
  })
  return { subtasks: q.data?.subtasks ?? [], jobs: q.data?.shellJobs ?? [], state: q.data?.state }
}

/** 对话里 "派出子任务" 步骤下的子任务列表。 */
export function SubtaskStepDetail({ taskId }: { taskId: string }) {
  const { subtasks } = useTaskWork(taskId, true)
  return <SubtaskList subtasks={subtasks} />
}

type TaskStates = Readonly<Record<string, { state?: string } | undefined>> | undefined

/** 页面用：输入框上方的计划栏，跟随对话最新任务；任务状态用对话流里的（实时），任务结束后不显示。 */
export function ConversationWorkDock({ entries, tasks }: { entries: readonly ChatEntry[]; tasks?: TaskStates }) {
  const latest = latestDockTask(entries)
  // 计划栏只放进行中的计划；任务结束后只在对话流里留折叠的计划卡（第 21.3.4.4 节，ADR-501）
  if (!latest || isTerminalTaskState(tasks?.[latest.taskId]?.state)) return null
  return <WorkDock plan={latest.plan} active />
}

/** 页面用（放在顶栏）：最新任务派出子任务 / 后台命令后显示按钮，点开右侧抽屉查看。 */
export function ConversationWorkChip({ entries, narrow }: { entries: readonly ChatEntry[]; narrow: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const latest = latestDockTask(entries)
  const work = useTaskWork(latest?.taskId, !!latest?.spawned)
  if (!latest?.spawned) return null
  return (
    <>
      <WorkChip subtasks={work.subtasks} jobs={work.jobs} onOpen={() => setOpen(true)} />
      <Drawer
        open={open}
        placement="right"
        title={t('workDock.panelTitle')}
        onClose={() => setOpen(false)}
        size={narrow ? '100%' : 400}
      >
        <WorkPanel subtasks={work.subtasks} jobs={work.jobs} />
      </Drawer>
    </>
  )
}
