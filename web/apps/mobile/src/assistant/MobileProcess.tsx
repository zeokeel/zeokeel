// 手机端处理过程一行（第 21.3.4.6 节，ADR-367，修 U1、U2、B4、B5）：与桌面同一归约（@zeokeel/api-client assistantThreadProcess）。
// 一行 "处理过程 · N 步 · 处理 X 秒"（操作栏为任务总时长 "共 Y 秒"，ADR-374），任务成功时中间失败只作灰色附注（ADR-373）；运行中显示当前动作；展开后按时间顺序列出思考（原生折叠，各自计时）、中间说明与步骤。
import { assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useNow } from '@zeokeel/ui'
import { type ReactNode, useState } from 'react'
import { AnswerBubble } from './AnswerBubble.tsx'
import { MobileStepList, useTitle } from './MobileSteps.tsx'
import { MobileConnectorNotices } from './MobileToolDetail.tsx'

type ChatEntry = assistantThread.ChatEntry
type ProcessGroup = assistantThread.ProcessGroup
const { elapsedText, processSummary, processTiming, thinkingElapsedMs, thinkingRunning } = assistantThread

/** 一段思考：一行计时，点开才显示模型原文（弱化）。 */
function MobileThinking({ entry, head, running }: { entry: ChatEntry; head: string; running: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState<boolean | undefined>(undefined)
  const expanded = open ?? running
  const text = entry.thinking ?? ''
  return (
    <div className="m-process-thinking" data-zk="m-process-thinking">
      <button
        type="button"
        className="m-process-thinking-head"
        aria-expanded={expanded}
        onClick={() => setOpen(!expanded)}
      >
        <span className="m-step-icon" aria-hidden="true">
          ·
        </span>
        <span>{head}</span>
        {text && <span aria-hidden="true">{expanded ? '▾' : '▸'}</span>}
      </button>
      {expanded && text && (
        <div className="m-stream-thinking-body">
          <div className="m-process-thinking-note">{t('assistantProcess.thinking.note')}</div>
          {running && text.length > 400 ? `…${text.slice(-400)}` : text}
        </div>
      )}
    </div>
  )
}

export function MobileProcessGroup({
  group,
  taskState,
  defaultOpen = false,
}: {
  group: ProcessGroup
  taskState?: string | undefined
  defaultOpen?: boolean
}) {
  const { t } = useTranslation()
  const title = useTitle()
  const [open, setOpen] = useState(defaultOpen)
  const sum = processSummary(group, taskState)
  const live = sum.status === 'running' || sum.status === 'thinking' || sum.status === 'working'
  const now = useNow(1000, live)
  const dur = (ms: number) => {
    const e = elapsedText(ms)
    return t(e.key, e.params)
  }
  const timing = processTiming(group)
  let label: string
  switch (sum.status) {
    case 'running':
      label = t('assistantProcess.title.running', { title: title(sum.current as ChatEntry) })
      break
    case 'thinking':
      label = t('assistantProcess.title.thinking')
      break
    case 'working': {
      // 两步之间：写出刚完成的步骤（ADR-503）
      const last = group.steps.at(-1)
      label = last
        ? t('assistantProcess.title.workingAfter', { title: title(last) })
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
    default: {
      const long = timing.ms !== undefined && timing.ms >= 1000
      label =
        sum.steps === 0
          ? long
            ? t('assistantProcess.title.thought', { time: dur(timing.ms as number) })
            : t('assistantProcess.title.thoughtShort')
          : long
            ? t('assistantProcess.title.done', { count: sum.steps, time: dur(timing.ms as number) })
            : t('assistantProcess.title.doneNoTime', { count: sum.steps })
    }
  }
  const icon = live
    ? '◌'
    : sum.status === 'failed'
      ? '!'
      : sum.status === 'waiting'
        ? '◷'
        : sum.status === 'stopped'
          ? '–'
          : '✓'

  const body: ReactNode[] = []
  let run: ChatEntry[] = []
  const flush = () => {
    if (run.length === 0) return
    const steps = run
    run = []
    body.push(<MobileStepList key={`s-${steps[0]?.id}`} steps={steps} taskState={taskState} />)
  }
  group.items.forEach((it, i) => {
    if (it.kind === 'step') {
      run.push(it.entry)
      return
    }
    flush()
    if (it.kind === 'text') {
      body.push(
        <div key={`x-${it.entry.id}`} className="m-process-text">
          <AnswerBubble text={it.entry.text ?? ''} />
        </div>,
      )
      return
    }
    const running = thinkingRunning(it.entry)
    const ms = thinkingElapsedMs(group, i, now)
    const head = running
      ? t('assistantProcess.thinking.running')
      : ms !== undefined && ms >= 1000
        ? t('assistantProcess.thinking.done', { time: dur(ms) })
        : t('assistantProcess.thinking.short')
    body.push(<MobileThinking key={`t-${it.entry.id}`} entry={it.entry} head={head} running={running} />)
  })
  flush()

  return (
    <div className="m-steps m-process" data-zk="m-chat-process" data-status={sum.status} data-steps={sum.steps}>
      <button
        type="button"
        className="m-steps-summary"
        data-action="m-process-toggle"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <span className={`m-step-icon m-steps-${live ? 'running' : sum.status}`} aria-hidden="true">
          {icon}
        </span>
        <span className="m-process-label">
          {label}
          {sum.status === 'done' && sum.failed > 0 && (
            // N3（ADR-373）：任务成功，中间失败的步骤只是灰色附注；与标题同一段文字、措辞中性（fix8 X6）
            <span className="m-process-meta" data-zk="m-process-retried">
              {` · ${t('assistantProcess.meta.stepErrors', { count: sum.failed })}`}
            </span>
          )}
        </span>
        <span aria-hidden="true">{open ? '▾' : '▸'}</span>
      </button>
      {open && <div className="m-steps-body">{body}</div>}
      <MobileConnectorNotices steps={group.steps} />
    </div>
  )
}
