// 步骤时间线与计划卡（第 21.3.4.3、21.3.4.4 节，ADR-327～330）：对话与任务详情共用。
// 归约与口径在 @zeokeel/api-client assistantThreadSteps；这里只做呈现（不出现能力 ID、不用彩色状态标签）。

import {
  CheckCircleOutlined,
  CheckOutlined,
  ClockCircleOutlined,
  ExclamationCircleOutlined,
  KeyOutlined,
  LoadingOutlined,
  MinusOutlined,
  PauseCircleOutlined,
  RightOutlined,
} from '@ant-design/icons'
import { type AppItemV2, assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, tokens, useNow } from '@zeokeel/ui'
import { lazy, type ReactNode, Suspense, useState } from 'react'
import { useApps } from '../../shared/apps.ts'
import { stepTargets } from './aiwork.ts'
import { BrowserToolDetail } from './BrowserChatParts.tsx'
import { FileToolDetail, FileToolTitle } from './FileToolDetail.tsx'
import { FullOutputLink } from './FullOutputLink.tsx'
import { McpStepIcon, McpToolDetail } from './McpToolDetail.tsx'
import type { ChatEntry } from './personalAssistant.ts'
import './stepTimeline.css'

// 派出子任务步骤下的子任务列表（ADR-501）：按需加载，避免与 WorkDock 互相引用
const SubtaskStepDetail = lazy(() => import('./WorkDock.tsx').then((m) => ({ default: m.SubtaskStepDetail })))

import { ConnectLink, TargetLink } from './ThreadView.tsx'
import { WebToolDetail, WebToolTitle } from './WebToolDetail.tsx'

const {
  elapsedText,
  mergeSteps,
  outputLines,
  localizeToolEntry,
  planProgress,
  stepElapsedMs,
  stepGroupSummary,
  stepLabel,
  stepState,
  withAppName,
} = assistantThread

type StepState = assistantThread.StepState
type ThreadPlan = assistantThread.ThreadPlan

const OUTPUT_HEAD_LINES = 8

/** 应用键 → 显示名；找不到时 undefined（不外露应用键）。 */
function useAppName(): (key: string | undefined) => string | undefined {
  const apps = useApps()
  return (key) => (key ? ((apps.data ?? []) as AppItemV2[]).find((a) => a.key === key)?.name || undefined : undefined)
}

/** 单步标题的纯文字（处理过程一行的 "正在〈步骤〉…" 用，ADR-367）。 */
export function useStepTitleString(): (entry: ChatEntry) => string {
  const { t } = useTranslation()
  const titleOf = useStepTitleText()
  const localize = useLocalizedToolEntry()
  return (raw) => {
    const entry = localize(raw)
    const l = titleOf(entry)
    return l.text ?? (l.key ? t(l.key, l.params) : (entry.title ?? t('assistantSteps.label.generic')))
  }
}

/** 工具名按界面语言显示（ADR-503，规则见 api-client 的 localizeToolEntry）。 */
export function useLocalizedToolEntry(): (entry: ChatEntry) => ChatEntry {
  const { t, i18n } = useTranslation()
  const zh = (i18n.language ?? '').startsWith('zh')
  const toolName = (id: string) => {
    const key = `assistantSteps.tool.${id}`
    return i18n.exists(key) ? t(key) : undefined
  }
  return (entry) => localizeToolEntry(entry, zh, toolName)
}

/** 单步标题的文字（摘要行 "正在〈步骤〉" 也用它）。 */
function useStepTitleText(): (entry: ChatEntry) => ReturnType<typeof withAppName> {
  const appName = useAppName()
  return (entry) => {
    const l = stepLabel(entry)
    return withAppName(l, appName(l.app))
  }
}

export function StepIcon({ state }: { state: StepState | 'pending' | 'in_progress' | 'done' }) {
  const icon =
    state === 'running' || state === 'in_progress' ? (
      <LoadingOutlined className="zk-step-spin" />
    ) : state === 'ok' || state === 'done' ? (
      <CheckOutlined />
    ) : state === 'error' ? (
      <ExclamationCircleOutlined />
    ) : state === 'waiting' ? (
      <ClockCircleOutlined />
    ) : state === 'auth' ? (
      <KeyOutlined />
    ) : state === 'pending' ? (
      <span className="zk-step-dot" />
    ) : (
      <MinusOutlined />
    )
  return (
    <span className="zk-step-icon" aria-hidden="true">
      {icon}
    </span>
  )
}

/** 单步业务标题（文件 / 联网沿用各自的业务化标题，内部能力换成业务话术）。 */
export function StepTitle({ entry: raw }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const entry = useLocalizedToolEntry()(raw)
  const l = useStepTitleText()(entry)
  const fallback = entry.title ?? t('assistantSteps.label.generic')
  const main = l.text ? (
    l.text
  ) : l.key ? (
    t(l.key, l.params)
  ) : entry.file ? (
    <FileToolTitle entry={entry} fallback={fallback} />
  ) : (
    <WebToolTitle entry={entry} fallback={fallback} />
  )
  return (
    <>
      <span className="zk-step-title">
        <McpStepIcon entry={entry} />
        {main}
      </span>
      {l.code && (
        <span className="zk-step-sub">
          <code>{l.code}</code>
        </span>
      )}
      {l.appName && <span className="zk-step-sub">· {l.appName}</span>}
    </>
  )
}

/** 命令与输出（终端样式）：输出先显示前 8 行，可展开全部；退出码非 0 / 超时标红；截断时给完整输出路径。 */
export function CommandOutput({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const [all, setAll] = useState(false)
  const o = entry.output
  if (!entry.command && !o) return null
  const out = outputLines(o?.stdout)
  const err = outputLines(o?.stderr)
  const shown = all ? out : out.slice(0, OUTPUT_HEAD_LINES)
  const errShown = all ? err : err.slice(0, Math.max(0, OUTPUT_HEAD_LINES - shown.length) || 3)
  const total = out.length + err.length
  const hidden = total > shown.length + errShown.length
  return (
    <div data-zk="step-command" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
      <pre className="zk-step-term">
        {entry.command && <div className="zk-step-term-cmd">{`$ ${entry.command}`}</div>}
        {shown.map((l, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: 输出行顺序固定
          <div key={`o${i}`}>{l === '' ? ' ' : l}</div>
        ))}
        {errShown.map((l, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: 输出行顺序固定
          <div key={`e${i}`} className="zk-step-term-err">
            {l === '' ? ' ' : l}
          </div>
        ))}
        {o && total === 0 && <div className="zk-step-term-meta">{t('assistantSteps.output.empty')}</div>}
        {o?.timedOut ? (
          <div className="zk-step-term-err">{t('assistantSteps.output.timedOut')}</div>
        ) : o?.exitCode !== undefined && o.exitCode !== 0 ? (
          <div className="zk-step-term-err" data-zk="step-exit-code">
            {t('assistantSteps.output.exitCode', { code: o.exitCode })}
          </div>
        ) : null}
      </pre>
      {(hidden || all) && total > OUTPUT_HEAD_LINES && (
        <button
          type="button"
          className="zk-step-link"
          data-action="step-output-toggle"
          onClick={() => setAll((v) => !v)}
        >
          {all ? t('assistantSteps.output.collapse') : t('assistantSteps.output.showAll', { count: total })}
        </button>
      )}
      {o?.truncated && (
        <span style={{ color: cssVar('color.textTertiary') }}>
          {o.fullOutput ? <FullOutputLink path={o.fullOutput} /> : t('assistantSteps.output.truncated')}
        </span>
      )}
    </div>
  )
}

/** 需要点开步骤才显示的详情：命令与输出、外部服务的出错说明（文件差异 / 网页来源 / 浏览器动作自带折叠，直接显示）。 */
function hasDetail(e: ChatEntry): boolean {
  return !!(e.command || e.output || e.mcp?.error)
}

function hasInlineDetail(e: ChatEntry): boolean {
  return !!(
    (e.file && !e.file.error && (e.file.diff || (e.file.files && e.file.files.length > 0))) ||
    e.web ||
    e.browser
  )
}

/** 一条步骤：状态图标 + 业务标题 + 次要对象 + 用时；有详情（命令输出、差异、网页、浏览器）时可展开。 */
export function StepRow({
  entry,
  taskState,
  now,
  defaultOpen = false,
  onNavigate,
}: {
  entry: ChatEntry
  taskState?: string | undefined
  now: number
  defaultOpen?: boolean
  onNavigate?: (() => void) | undefined
}) {
  const { t } = useTranslation()
  const state = stepState(entry, taskState)
  const detail = hasDetail(entry)
  const [open, setOpen] = useState(defaultOpen)
  const ms = stepElapsedMs(entry, now)
  const showTime = ms !== undefined && (state === 'running' || ms >= 1000)
  const target =
    entry.card && entry.card.type !== 'file' && entry.card.app && entry.card.object
      ? {
          app: entry.card.app,
          object: entry.card.object,
          ...(entry.card.recordId ? { recordId: entry.card.recordId } : {}),
        }
      : entry.target
  const head: ReactNode = (
    <>
      <StepIcon state={state} />
      <StepTitle entry={entry} />
      {showTime && ms !== undefined && (
        <span className="zk-step-time">{t(elapsedText(ms).key, elapsedText(ms).params)}</span>
      )}
      {entry.sideEffect && entry.capabilityId !== 'bash' && (
        <span className="zk-step-time">{t('personalAssistant.tool.sideEffect')}</span>
      )}
      {(state === 'error' || state === 'stopped' || state === 'skipped' || state === 'waiting' || state === 'auth') && (
        <span className={state === 'error' ? 'zk-step-state-text' : 'zk-step-time'}>
          {t(`assistantSteps.status.${state}`)}
        </span>
      )}
      {detail && <RightOutlined aria-hidden="true" style={{ fontSize: 9, color: cssVar('color.textTertiary') }} />}
    </>
  )
  return (
    <div
      className="zk-step-row"
      data-zk="chat-tool"
      data-status={entry.toolStatus ?? 'started'}
      data-step-state={state}
      title={t(`assistantSteps.status.${state}`)}
    >
      {detail ? (
        <button
          type="button"
          className="zk-step-head"
          data-action="step-toggle"
          aria-expanded={open}
          onClick={() => setOpen((v) => !v)}
        >
          {head}
        </button>
      ) : (
        <div className="zk-step-head">{head}</div>
      )}
      {(target && entry.toolStatus === 'ok') || entry.connectUrl ? (
        <div className="zk-step-detail" style={{ flexDirection: 'row', flexWrap: 'wrap', gap: tokens.space[3] }}>
          {target && entry.toolStatus === 'ok' && (
            <TargetLink target={target} {...(onNavigate ? { onNavigate } : {})} />
          )}
          {entry.connectUrl && <ConnectLink url={entry.connectUrl} onNavigate={onNavigate} />}
        </div>
      ) : null}
      {detail && open && (
        <div className="zk-step-detail">
          <CommandOutput entry={entry} />
          <McpToolDetail entry={entry} />
        </div>
      )}
      {entry.capabilityId === 'spawn_subtasks' && entry.toolStatus === 'ok' && (
        <div className="zk-step-detail">
          <Suspense fallback={null}>
            <SubtaskStepDetail taskId={entry.taskId} />
          </Suspense>
        </div>
      )}
      {hasInlineDetail(entry) && (
        <div className="zk-step-detail">
          <FileToolDetail entry={entry} />
          <WebToolDetail entry={entry} />
          <BrowserToolDetail entry={entry} />
        </div>
      )}
    </div>
  )
}

/** 合并后的同类步骤："读取了 3 个文件"，点开逐条。 */
function MergedRow({
  run,
  taskState,
  now,
  onNavigate,
}: {
  run: assistantThread.StepRun
  taskState?: string | undefined
  now: number
  onNavigate?: (() => void) | undefined
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const m = run.merged
  if (!m) return null
  return (
    <div className="zk-step-row" data-zk="chat-step-merged" data-count={run.entries.length} data-step-state="ok">
      <button
        type="button"
        className="zk-step-head"
        data-action="step-merged-toggle"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <StepIcon state="ok" />
        <span className="zk-step-title">{t(m.key, m.params)}</span>
        <RightOutlined aria-hidden="true" style={{ fontSize: 9, color: cssVar('color.textTertiary') }} />
      </button>
      {open && (
        <div className="zk-step-children">
          {run.entries.map((e) => (
            <StepRow key={e.id} entry={e} taskState={taskState} now={now} onNavigate={onNavigate} />
          ))}
        </div>
      )}
    </div>
  )
}

/** 步骤列表（展开态）：连续同类合并。任务详情直接使用。 */
export function StepList({
  steps,
  taskState,
  onNavigate,
}: {
  steps: readonly ChatEntry[]
  taskState?: string | undefined
  onNavigate?: (() => void) | undefined
}) {
  const running = steps.some((s) => stepState(s, taskState) === 'running')
  const now = useNow(1000, running)
  return (
    <div data-zk="chat-steps-body" style={{ display: 'flex', flexDirection: 'column' }}>
      {mergeSteps(steps).map((r) =>
        r.merged ? (
          <MergedRow key={r.id} run={r} taskState={taskState} now={now} onNavigate={onNavigate} />
        ) : (
          <StepRow
            key={r.id}
            entry={r.entries[0] as ChatEntry}
            taskState={taskState}
            now={now}
            onNavigate={onNavigate}
          />
        ),
      )}
    </div>
  )
}

/** 摘要行的标题（与手机端同一口径）。 */
export function useStepSummaryLabel(
  steps: readonly ChatEntry[],
  taskState: string | undefined,
): {
  status: assistantThread.StepSummaryStatus
  label: string
  total: number
} {
  const { t } = useTranslation()
  const titleOf = useStepTitleText()
  const sum = stepGroupSummary(steps, taskState)
  let label: string
  if (sum.status === 'running') {
    const cur = sum.current as ChatEntry
    const l = titleOf(cur)
    const title = l.text ?? (l.key ? t(l.key, l.params) : (cur.title ?? t('assistantSteps.label.generic')))
    label = t('assistantSteps.summary.running', { title, count: sum.total })
  } else if (sum.status === 'failed') {
    label = t('assistantSteps.summary.failed', { count: sum.total, failed: sum.failed })
  } else {
    label = t(`assistantSteps.summary.${sum.status}`, { count: sum.total })
  }
  return { status: sum.status, label, total: sum.total }
}

/**
 * 连续步骤折叠为一行摘要（ADR-224、327）：摘要状态看任务状态（任务没结束不显示已完成）；
 * 点击展开为步骤列表；步骤给出的应用去处与 "去授权" 在折叠时也直接列出。
 */
export function StepGroup({
  steps,
  taskState,
  onNavigate,
  defaultOpen = false,
}: {
  steps: ChatEntry[]
  taskState?: string | undefined
  onNavigate?: (() => void) | undefined
  defaultOpen?: boolean
}) {
  const targets = stepTargets(steps)
  const { t } = useTranslation()
  const [open, setOpen] = useState(defaultOpen)
  const sum = useStepSummaryLabel(steps, taskState)
  const connects = [...new Set(steps.flatMap((e) => (e.connectUrl ? [e.connectUrl] : [])))]
  const icon =
    sum.status === 'running' || sum.status === 'working' ? (
      <span className="zk-ai-pulse" aria-hidden="true" />
    ) : sum.status === 'waiting' ? (
      <ClockCircleOutlined aria-hidden="true" style={{ color: cssVar('color.warning') }} />
    ) : sum.status === 'failed' ? (
      <ExclamationCircleOutlined aria-hidden="true" style={{ color: cssVar('color.error') }} />
    ) : sum.status === 'done' ? (
      <CheckCircleOutlined aria-hidden="true" style={{ color: cssVar('color.success') }} />
    ) : (
      <PauseCircleOutlined aria-hidden="true" style={{ color: cssVar('color.textTertiary') }} />
    )
  return (
    <div
      data-zk="chat-steps"
      data-status={sum.status}
      data-count={sum.total}
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}
    >
      <button
        type="button"
        className="zk-ai-steps-summary"
        data-action="assistant-steps-toggle"
        aria-expanded={open}
        title={open ? t('assistantSteps.summary.collapse') : t('assistantSteps.summary.expand')}
        onClick={() => setOpen((v) => !v)}
        style={{ alignSelf: 'flex-start' }}
      >
        {icon}
        <span data-zk="chat-steps-label">{sum.label}</span>
        <RightOutlined aria-hidden="true" />
      </button>
      {open && (
        <div className="zk-step-children">
          <StepList steps={steps} taskState={taskState} onNavigate={onNavigate} />
        </div>
      )}
      {!open && connects.length > 0 && (
        <div data-zk="chat-steps-connect" style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[3] }}>
          {connects.map((u) => (
            <ConnectLink key={u} url={u} onNavigate={onNavigate} />
          ))}
        </div>
      )}
      {!open && targets.length > 0 && (
        <div
          data-zk="chat-steps-targets"
          style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[3], fontSize: tokens.font.size.xs }}
        >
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

/**
 * 计划卡：每任务一张，"计划 · 已完成 x/y"，进行中默认展开、结束后默认折叠；空计划不显示。
 * 对话里进行中的计划固定在输入框上方（WorkDock，ADR-501）；对话流只在任务结束后显示计划卡，传 defaultOpen=false 只留一行。
 */
export function PlanCard({
  plan,
  active,
  defaultOpen,
}: {
  plan: ThreadPlan | undefined
  active: boolean
  defaultOpen?: boolean
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState<boolean | undefined>(undefined)
  const p = planProgress(plan)
  if (!plan || p.total === 0) return null
  const expanded = open ?? defaultOpen ?? active
  return (
    <section className="zk-plan-card" data-zk="chat-plan" data-done={p.done} data-total={p.total}>
      <button
        type="button"
        className="zk-plan-head"
        data-action="plan-toggle"
        aria-expanded={expanded}
        title={expanded ? t('assistantSteps.plan.collapse') : t('assistantSteps.plan.expand')}
        onClick={() => setOpen(!expanded)}
      >
        <StepIcon state={p.complete ? 'done' : active ? 'in_progress' : 'pending'} />
        <strong style={{ fontWeight: tokens.font.weight.semibold }}>{t('assistantSteps.plan.title')}</strong>
        <span className="zk-plan-progress">{t('assistantSteps.plan.progress', { done: p.done, total: p.total })}</span>
        {!expanded && active && p.current && <span className="zk-step-sub">· {p.current}</span>}
        <RightOutlined aria-hidden="true" />
      </button>
      <div className="zk-plan-bar" aria-hidden="true">
        <span style={{ width: `${Math.round((p.done / p.total) * 100)}%` }} />
      </div>
      {!active && !p.complete && (
        <div className="zk-step-sub" data-zk="plan-ended">
          {t('assistantSteps.plan.ended')}
        </div>
      )}
      {expanded && (
        <ul className="zk-plan-list">
          {plan.items.map((it, i) => (
            <li
              // biome-ignore lint/suspicious/noArrayIndexKey: 计划整表替换，按位置对应
              key={i}
              className="zk-plan-item"
              data-item-status={it.status}
              aria-label={`${it.title}（${t(`assistantSteps.plan.status.${it.status}`)}）`}
            >
              <StepIcon state={it.status === 'in_progress' && !active ? 'pending' : it.status} />
              <span>{it.title}</span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
