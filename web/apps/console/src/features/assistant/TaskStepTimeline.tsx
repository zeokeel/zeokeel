// 任务详情的业务化时间线（第 21.3.4.3 节，ADR-330，修 P10 / B3）：重放任务事件得到与对话相同的条目，
// 计划卡在上，步骤列表（展开态）与关键状态在下；时间为相对任务开始的偏移，完整时间在悬停提示里。
import { type AgentTaskEvent, assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, tokens } from '@zeokeel/ui'
import type { ReactNode } from 'react'
import { useDateTime } from '../../shared/datetime.ts'
import { AnswerMarkdown } from './AnswerMarkdown.tsx'
import type { ChatEntry, ConversationState } from './personalAssistant.ts'
import './stepTimeline.css'
import { PlanCard, StepList } from './StepTimeline.tsx'

const { applyAgentEvent, countSteps, elapsedText, groupThread, initialConversationState, isTerminalTaskState } =
  assistantThread

export interface ReplayedTask {
  chat: ConversationState
  /** 条目首次出现时的事件时间（相对时间用）。 */
  firstAt: Map<string, string>
  startAt?: string
}

/** 重放事件：得到对话条目与每条首次出现的时间。 */
export function replayTaskEvents(events: readonly AgentTaskEvent[]): ReplayedTask {
  let chat = initialConversationState()
  const firstAt = new Map<string, string>()
  for (const e of events) {
    chat = applyAgentEvent(chat, e)
    for (const x of chat.entries) if (!firstAt.has(x.id) && e.at) firstAt.set(x.id, e.at)
  }
  const startAt = events.find((e) => e.at)?.at
  return { chat, firstAt, ...(startAt ? { startAt } : {}) }
}

/** 统一计数口径（B3）：执行步骤 = 显示出来的工具调用。 */
export function taskStepCount(events: readonly AgentTaskEvent[]): number {
  return countSteps(replayTaskEvents(events).chat.entries)
}

function clip(s: string, n: number): string {
  const t = s.replace(/\s+/g, ' ').trim()
  return t.length > n ? `${t.slice(0, n)}…` : t
}

export function TaskStepTimeline({ events, taskState }: { events: readonly AgentTaskEvent[]; taskState?: string }) {
  const { t } = useTranslation()
  const dt = useDateTime({ seconds: true })
  const { chat, firstAt, startAt } = replayTaskEvents(events)
  const state = taskState ?? chat.taskState
  const base = startAt ? Date.parse(startAt) : Number.NaN
  const offset = (at: string | undefined): ReactNode => {
    if (!at || !Number.isFinite(base)) return <span />
    const ms = Math.max(0, Date.parse(at) - base)
    const e = elapsedText(ms)
    return (
      <span title={dt(at)} data-zk="timeline-offset">
        {t('assistantSteps.detail.offset', { value: t(e.key, e.params) })}
      </span>
    )
  }
  const rows: ReactNode[] = []
  const plan = chat.entries.find((e) => e.kind === 'plan')
  for (const item of groupThread(chat.entries)) {
    if (item.kind === 'steps') {
      const first = item.entries[0] as ChatEntry
      rows.push(
        <Row key={item.id} time={offset(first.startedAt ?? firstAt.get(first.id))}>
          <StepList steps={item.entries} taskState={state} />
        </Row>,
      )
      continue
    }
    const e = item.entry
    const at = firstAt.get(e.id)
    const line = rowText(e)
    if (line)
      rows.push(
        <Row key={e.id} time={offset(at)}>
          {line}
        </Row>,
      )
  }
  return (
    <div data-zk="task-step-timeline" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      {plan && <PlanCard plan={plan.plan} active={!isTerminalTaskState(state)} />}
      {rows}
    </div>
  )

  function rowText(e: ChatEntry): ReactNode {
    const muted = { color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }
    switch (e.kind) {
      case 'assistant':
      case 'result':
        // 回答按 Markdown 渲染（B13，ADR-367），与对话里一致
        return e.text?.trim() ? (
          <div
            data-zk="timeline-assistant"
            style={{ color: cssVar('color.text'), overflowWrap: 'anywhere', fontSize: tokens.font.size.md - 1 }}
          >
            <AnswerMarkdown text={e.text} />
          </div>
        ) : null
      case 'question':
        return (
          <span style={muted}>
            {t('assistantSteps.detail.waiting')}
            {e.questions?.[0]?.text ? `：${clip(e.questions[0].text, 80)}` : ''}
          </span>
        )
      case 'notice':
        switch (e.noticeCode) {
          case 'waiting_approval':
            return (
              <span style={{ ...muted, color: cssVar('color.warning') }}>{t('assistantSteps.detail.waiting')}</span>
            )
          case 'failed':
            return (
              <span data-zk="timeline-failed" style={{ ...muted, color: cssVar('color.error') }}>
                {t('assistantSteps.detail.failed')}
                {e.notice?.errorMessage ? `：${e.notice.errorMessage}` : ''}
              </span>
            )
          case 'blocked':
            return (
              <span style={{ ...muted, color: cssVar('color.warning') }}>
                {t('assistantSteps.detail.blocked')}
                {e.notice?.errorMessage ? `：${e.notice.errorMessage}` : ''}
              </span>
            )
          case 'cancelled':
            return <span style={muted}>{t('assistantSteps.detail.cancelled')}</span>
          default:
            return null
        }
      default:
        return null
    }
  }
}

function Row({ time, children }: { time: ReactNode; children: ReactNode }) {
  return (
    <div data-zk="timeline-item" style={{ display: 'flex', gap: tokens.space[3], alignItems: 'flex-start' }}>
      <span className="zk-timeline-time">{time}</span>
      <div style={{ flex: 1, minWidth: 0 }}>{children}</div>
    </div>
  )
}
