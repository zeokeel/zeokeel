// 处理过程一行（第 21.3.4.6 节，ADR-367，修 U1、U2、B4、B5）：一轮回答上方只有一行 "处理过程 · N 步 · 用时 X 秒"，
// 运行中显示当前动作；展开后按时间顺序列出思考片段（各自计时，原文再点一下才显示）、中间说明与步骤。
// 归约与口径在 @zeokeel/api-client assistantThreadProcess；单步行、合并同类沿用 StepTimeline。

import {
  CheckOutlined,
  ClockCircleOutlined,
  ExclamationCircleOutlined,
  PauseCircleOutlined,
  RightOutlined,
} from '@ant-design/icons'
import { assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, useNow } from '@zeokeel/ui'
import { type ReactNode, useState } from 'react'
import { AnswerMarkdown } from './AnswerMarkdown.tsx'
import { stepTargets } from './aiwork.ts'
import type { ChatEntry } from './personalAssistant.ts'
import './processGroup.css'
import { ConnectorStepNoticeList } from '../connectors/ConnectorThreadCards.tsx'
import { StepList, useStepTitleString } from './StepTimeline.tsx'
import { ConnectLink, TargetLink } from './ThreadView.tsx'

const { elapsedText, processSummary, processTiming, thinkingElapsedMs, thinkingRunning } = assistantThread
type ProcessGroup = assistantThread.ProcessGroup
type ProcessItem = assistantThread.ProcessItem

/** 时长文字："N 秒" / "M 分 S 秒"。 */
function useDuration(): (ms: number) => string {
  const { t } = useTranslation()
  return (ms) => {
    const e = elapsedText(ms)
    return t(e.key, e.params)
  }
}

/** 一段思考：默认只显示 "已思考 N 秒"，点开才看模型原文（原样保留，不翻译，弱化显示）。 */
function ThinkingItem({ group, index, now }: { group: ProcessGroup; index: number; now: number }) {
  const { t } = useTranslation()
  const dur = useDuration()
  const it = group.items[index] as Extract<ProcessItem, { kind: 'thinking' }>
  const e = it.entry
  const running = thinkingRunning(e)
  const [open, setOpen] = useState<boolean | undefined>(undefined)
  const expanded = open ?? running
  const ms = thinkingElapsedMs(group, index, now)
  const label = running
    ? ms !== undefined && ms >= 1000
      ? t('assistantProcess.thinking.runningElapsed', { time: dur(ms) })
      : t('assistantProcess.thinking.running')
    : ms !== undefined && ms >= 1000
      ? t('assistantProcess.thinking.done', { time: dur(ms) })
      : t('assistantProcess.thinking.short')
  const body = e.thinking ?? ''
  return (
    <div className="zk-process-thinking" data-zk="process-thinking" data-state={running ? 'running' : 'done'}>
      <button
        type="button"
        className="zk-process-thinking-head"
        data-action="process-thinking-toggle"
        aria-expanded={expanded}
        onClick={() => setOpen(!expanded)}
      >
        <span className="zk-step-icon" aria-hidden="true">
          {running ? <span className="zk-ai-pulse" /> : <span className="zk-process-thought-dot" />}
        </span>
        <span>{label}</span>
        {body && <RightOutlined aria-hidden="true" className="zk-process-chevron" />}
      </button>
      {expanded && body && (
        <div className="zk-process-thinking-body" data-zk="process-thinking-body" data-running={running}>
          <span className="zk-process-thinking-note">{t('assistantProcess.thinking.note')}</span>
          {running && body.length > 600 ? `…${body.slice(-600)}` : body}
          {e.thinkingTruncated && !running && (
            <span className="zk-process-thinking-note">{t('assistantProcess.thinking.truncated')}</span>
          )}
        </div>
      )}
    </div>
  )
}

/** 展开后的时间线：连续的步骤用步骤列表（合并同类），思考与说明各占一行。 */
function ProcessBody({
  group,
  taskState,
  now,
  onNavigate,
}: {
  group: ProcessGroup
  taskState?: string | undefined
  now: number
  onNavigate?: (() => void) | undefined
}) {
  const nodes: ReactNode[] = []
  let run: ChatEntry[] = []
  const flush = () => {
    if (run.length === 0) return
    const steps = run
    run = []
    nodes.push(<StepList key={`steps-${steps[0]?.id}`} steps={steps} taskState={taskState} onNavigate={onNavigate} />)
  }
  group.items.forEach((it, i) => {
    if (it.kind === 'step') {
      run.push(it.entry)
      return
    }
    flush()
    if (it.kind === 'thinking') {
      nodes.push(<ThinkingItem key={`th-${it.entry.id}`} group={group} index={i} now={now} />)
      return
    }
    nodes.push(
      <div key={`tx-${it.entry.id}`} className="zk-process-text" data-zk="process-text">
        <AnswerMarkdown text={it.entry.text ?? ''} onNavigate={onNavigate} />
      </div>,
    )
  })
  flush()
  return (
    <div className="zk-process-body" data-zk="process-body">
      {nodes}
    </div>
  )
}

/**
 * 处理过程一行：完成 "处理过程 · N 步 · 处理 X 秒"（只有思考时 "已思考 N 秒"；操作栏是任务总时长 "共 Y 秒"，ADR-374），
 * 任务成功但中间有失败步骤时 ✓ + 灰色 "其中 N 步出错"（ADR-373、376），运行中 "正在〈当前动作〉…"，
 * 等员工 "等你处理"，真正没跑完又被停止的才是 "已停止"（B4）；运行中只有最新一段显示进行中（B5）。
 */
export function ProcessGroupView({
  group,
  taskState,
  onNavigate,
  defaultOpen = false,
}: {
  group: ProcessGroup
  taskState?: string | undefined
  onNavigate?: (() => void) | undefined
  defaultOpen?: boolean
}) {
  const { t } = useTranslation()
  const dur = useDuration()
  const titleOf = useStepTitleString()
  const [open, setOpen] = useState(defaultOpen)
  const sum = processSummary(group, taskState)
  const live = sum.status === 'running' || sum.status === 'thinking' || sum.status === 'working'
  const now = useNow(1000, live || group.items.some((i) => i.kind === 'thinking' && thinkingRunning(i.entry)))
  const timing = processTiming(group)
  const thinkingOnly = sum.steps === 0
  const start = timing.startedAt ? Date.parse(timing.startedAt) : undefined
  const sofar = start !== undefined ? Math.max(0, now - start) : undefined

  let label: string
  switch (sum.status) {
    case 'running':
      label = t('assistantProcess.title.running', { title: titleOf(sum.current as ChatEntry) })
      break
    case 'thinking':
      label = t('assistantProcess.title.thinking')
      break
    case 'working': {
      // 两步之间（模型在想下一步）：写出刚完成的步骤，员工知道助理在做什么（ADR-503）
      const last = group.steps.at(-1)
      label = last
        ? t('assistantProcess.title.workingAfter', { title: titleOf(last) })
        : t('assistantProcess.title.working')
      break
    }
    case 'waiting':
      label = t('assistantProcess.title.waiting', { count: sum.steps })
      break
    case 'failed':
      label = t('assistantProcess.title.failed', { count: sum.steps, failed: sum.failed })
      break
    case 'stopped':
      label = t('assistantProcess.title.stopped', { count: sum.steps })
      break
    default:
      if (thinkingOnly) {
        label =
          timing.ms !== undefined && timing.ms >= 1000
            ? t('assistantProcess.title.thought', { time: dur(timing.ms) })
            : t('assistantProcess.title.thoughtShort')
      } else {
        label =
          timing.ms !== undefined && timing.ms >= 1000
            ? t('assistantProcess.title.done', { count: sum.steps, time: dur(timing.ms) })
            : t('assistantProcess.title.doneNoTime', { count: sum.steps })
      }
  }
  // 运行中的补充：步数与已用时
  const meta: string[] = []
  if (live) {
    if (sum.steps > 0) meta.push(t('assistantProcess.meta.steps', { count: sum.steps }))
    // 展开纯思考时，思考项自己已经显示计时，外层摘要不再重复同一秒数
    if (sofar !== undefined && sofar >= 1000 && !(open && sum.status === 'thinking'))
      meta.push(t('assistantProcess.meta.elapsed', { time: dur(sofar) }))
  }

  const retried = sum.status === 'done' && sum.failed > 0
  const icon = live ? (
    <span className="zk-ai-pulse" aria-hidden="true" />
  ) : sum.status === 'waiting' ? (
    <ClockCircleOutlined aria-hidden="true" style={{ color: cssVar('color.warning') }} />
  ) : sum.status === 'failed' ? (
    <ExclamationCircleOutlined aria-hidden="true" style={{ color: cssVar('color.error') }} />
  ) : sum.status === 'stopped' ? (
    <PauseCircleOutlined aria-hidden="true" />
  ) : (
    <CheckOutlined aria-hidden="true" />
  )
  const targets = stepTargets(group.steps)
  const connects = [...new Set(group.steps.flatMap((e) => (e.connectUrl ? [e.connectUrl] : [])))]
  return (
    <div
      className="zk-process"
      data-zk="chat-process"
      data-status={sum.status}
      data-steps={sum.steps}
      data-task={group.taskId}
    >
      <button
        type="button"
        className="zk-process-summary"
        data-action="assistant-process-toggle"
        aria-expanded={open}
        title={open ? t('assistantProcess.collapse') : t('assistantProcess.expand')}
        onClick={() => setOpen((v) => !v)}
      >
        <span className="zk-process-icon">{icon}</span>
        {/* 附注与标题放在同一段文字里，" · " 间距与标题内一致（fix8 X6） */}
        <span data-zk="chat-process-label" className={live ? 'zk-process-label zk-process-live' : 'zk-process-label'}>
          {label}
          {meta.length > 0 && <span className="zk-process-meta">{` · ${meta.join(' · ')}`}</span>}
          {retried && (
            // N3（ADR-373）：任务成功，中间失败的步骤只是灰色附注；是否真的重试过判断不了，措辞中性（fix8 X6）
            <span className="zk-process-meta" data-zk="chat-process-retried">
              {` · ${t('assistantProcess.meta.stepErrors', { count: sum.failed })}`}
            </span>
          )}
        </span>
        <RightOutlined aria-hidden="true" className="zk-process-chevron" />
      </button>
      {open && <ProcessBody group={group} taskState={taskState} now={now} onNavigate={onNavigate} />}
      <ConnectorStepNoticeList steps={group.steps} onNavigate={onNavigate} />
      {!open && connects.length > 0 && (
        <div data-zk="chat-steps-connect" className="zk-process-links">
          {connects.map((u) => (
            <ConnectLink key={u} url={u} onNavigate={onNavigate} />
          ))}
        </div>
      )}
      {!open && targets.length > 0 && (
        <div data-zk="chat-steps-targets" className="zk-process-links">
          {targets.map((tg) => (
            <TargetLink
              key={`${tg.app}/${tg.object}/${tg.recordId ?? ''}`}
              target={tg}
              {...(onNavigate ? { onNavigate } : {})}
            />
          ))}
        </div>
      )}
    </div>
  )
}
