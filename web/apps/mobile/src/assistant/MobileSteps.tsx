// 手机端步骤折叠与计划卡（第 21.3.4.3、21.3.4.4 节，ADR-328、330，修 B4）：
// 与桌面同一归约（@zeokeel/api-client assistantThreadSteps）：连续步骤一行摘要，展开后合并同类、显示命令与输出。
import { type AppItemV2, assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useState } from 'react'
import { useApps } from '../pages/AppsPage.tsx'
import { MobileFileDetail, MobileFileStepTitle } from './FileStep.tsx'
import { MobileBrowserDetail, MobileMcpDetail, MobileWebDetail } from './MobileToolDetail.tsx'

type ChatEntry = assistantThread.ChatEntry
type ThreadPlan = assistantThread.ThreadPlan
const {
  localizeToolEntry,
  mergeSteps,
  outputLines,
  planProgress,
  stepGroupSummary,
  stepLabel,
  stepState,
  withAppName,
} = assistantThread

const HEAD_LINES = 8
const ICON: Record<string, string> = {
  running: '◌',
  ok: '✓',
  error: '!',
  waiting: '◷',
  auth: '○',
  skipped: '–',
  stopped: '–',
  pending: '○',
  in_progress: '◌',
  done: '✓',
}

export function useTitle(): (e: ChatEntry) => string {
  const { t, i18n } = useTranslation()
  const apps = useApps()
  const zh = (i18n.language ?? '').startsWith('zh')
  const toolName = (id: string) =>
    i18n.exists(`assistantSteps.tool.${id}`) ? t(`assistantSteps.tool.${id}`) : undefined
  return (raw) => {
    // 工具名按界面语言显示（ADR-503）
    const e = localizeToolEntry(raw, zh, toolName)
    if (e.web?.kind === 'search' && e.web.query && typeof e.web.count === 'number')
      return t('assistantSteps.toolDetail.webSearchTitle', { query: e.web.query, count: e.web.count })
    if (e.web?.kind === 'fetch' && (e.web.title || e.web.site))
      return t('assistantSteps.toolDetail.webFetchTitle', { name: e.web.title ?? e.web.site ?? '' })
    const l = stepLabel(e)
    const name = l.app ? ((apps.data ?? []) as AppItemV2[]).find((a) => a.key === l.app)?.name : undefined
    const r = withAppName(l, name)
    const main = r.text ?? (r.key ? t(r.key, r.params) : (e.title ?? t('assistantSteps.label.generic')))
    return r.appName ? `${main} · ${r.appName}` : main
  }
}

function MobileCommand({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const [all, setAll] = useState(false)
  if (!entry.command && !entry.output) return null
  const o = entry.output
  const lines = [...outputLines(o?.stdout), ...outputLines(o?.stderr)]
  const shown = all ? lines : lines.slice(0, HEAD_LINES)
  return (
    <div className="m-step-term-wrap" data-zk="m-step-command">
      <pre className="m-step-term">
        {entry.command && <div className="m-step-term-cmd">{`$ ${entry.command}`}</div>}
        {shown.map((l, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: 输出行顺序固定
          <div key={i}>{l === '' ? ' ' : l}</div>
        ))}
        {o?.timedOut ? (
          <div className="m-step-term-err">{t('assistantSteps.output.timedOut')}</div>
        ) : o?.exitCode !== undefined && o.exitCode !== 0 ? (
          <div className="m-step-term-err">{t('assistantSteps.output.exitCode', { code: o.exitCode })}</div>
        ) : null}
      </pre>
      {lines.length > HEAD_LINES && (
        <button type="button" className="m-step-link" onClick={() => setAll((v) => !v)}>
          {all ? t('assistantSteps.output.collapse') : t('assistantSteps.output.showAll', { count: lines.length })}
        </button>
      )}
    </div>
  )
}

function MobileStep({ entry, taskState }: { entry: ChatEntry; taskState?: string | undefined }) {
  const { t } = useTranslation()
  const title = useTitle()
  const st = stepState(entry, taskState)
  return (
    <div className="m-step-row" data-zk="m-chat-tool" data-step-state={st}>
      <div className="m-step-head">
        <span className="m-step-icon" aria-hidden="true">
          {ICON[st]}
        </span>
        <span className="m-step-title">{entry.file ? <MobileFileStepTitle entry={entry} /> : title(entry)}</span>
        {st !== 'ok' && st !== 'running' && <span className="m-step-state">{t(`assistantSteps.status.${st}`)}</span>}
      </div>
      <MobileCommand entry={entry} />
      <MobileFileDetail entry={entry} />
      <MobileWebDetail entry={entry} />
      <MobileMcpDetail entry={entry} />
      <MobileBrowserDetail entry={entry} />
    </div>
  )
}

/** 步骤列表（展开态）：连续同类合并（处理过程展开后也用它，ADR-367）。 */
export function MobileStepList({ steps, taskState }: { steps: ChatEntry[]; taskState?: string | undefined }) {
  const { t } = useTranslation()
  return (
    <>
      {mergeSteps(steps).map((r) =>
        r.merged ? (
          <details key={r.id} className="m-step-row" data-zk="m-chat-step-merged">
            <summary className="m-step-head">
              <span className="m-step-icon" aria-hidden="true">
                ✓
              </span>
              <span className="m-step-title">{t(r.merged.key, r.merged.params)}</span>
            </summary>
            {r.entries.map((e) => (
              <MobileStep key={e.id} entry={e} taskState={taskState} />
            ))}
          </details>
        ) : (
          <MobileStep key={r.id} entry={r.entries[0] as ChatEntry} taskState={taskState} />
        ),
      )}
    </>
  )
}

/** 一组连续步骤：一行摘要（任务未结束不显示已完成），点开看合并后的步骤。 */
export function MobileStepGroup({
  steps,
  taskState,
  defaultOpen = false,
}: {
  steps: ChatEntry[]
  taskState?: string | undefined
  defaultOpen?: boolean
}) {
  const { t } = useTranslation()
  const title = useTitle()
  const [open, setOpen] = useState(defaultOpen)
  const sum = stepGroupSummary(steps, taskState)
  const label =
    sum.status === 'running'
      ? t('assistantSteps.summary.running', { title: title(sum.current as ChatEntry), count: sum.total })
      : sum.status === 'failed'
        ? t('assistantSteps.summary.failed', { count: sum.total, failed: sum.failed })
        : t(`assistantSteps.summary.${sum.status}`, { count: sum.total })
  const icon =
    sum.status === 'running' || sum.status === 'working'
      ? '◌'
      : sum.status === 'done'
        ? '✓'
        : sum.status === 'failed'
          ? '!'
          : sum.status === 'waiting'
            ? '◷'
            : '–'
  return (
    <div className="m-steps" data-zk="m-chat-steps" data-status={sum.status} data-count={sum.total}>
      <button
        type="button"
        className="m-steps-summary"
        data-action="m-steps-toggle"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <span className={`m-step-icon m-steps-${sum.status}`} aria-hidden="true">
          {icon}
        </span>
        <span>{label}</span>
        <span aria-hidden="true">{open ? '▾' : '▸'}</span>
      </button>
      {open && (
        <div className="m-steps-body">
          <MobileStepList steps={steps} taskState={taskState} />
        </div>
      )}
    </div>
  )
}

/** 计划卡（手机端单列）：进度 x/y，进行中默认展开。 */
export function MobilePlanCard({ plan, active }: { plan: ThreadPlan | undefined; active: boolean }) {
  const { t } = useTranslation()
  const p = planProgress(plan)
  if (!plan || p.total === 0) return null
  return (
    <details className="m-plan-card" data-zk="m-chat-plan" open={active}>
      <summary className="m-plan-head">
        <strong>{t('assistantSteps.plan.title')}</strong>
        <span className="m-plan-progress">{t('assistantSteps.plan.progress', { done: p.done, total: p.total })}</span>
      </summary>
      {!active && !p.complete && (
        <div className="m-plan-ended" data-zk="m-plan-ended">
          {t('assistantSteps.plan.ended')}
        </div>
      )}
      <ul className="m-plan-list">
        {plan.items.map((it, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: 计划整表替换，按位置对应
          <li key={i} className="m-plan-item" data-item-status={it.status}>
            <span className="m-step-icon" aria-hidden="true">
              {ICON[it.status]}
            </span>
            <span>{it.title}</span>
          </li>
        ))}
      </ul>
    </details>
  )
}
