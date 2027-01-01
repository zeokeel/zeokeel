// 处理过程（第 21.3.4.6 节，ADR-367，修 U1、U2、B4、B5）：一轮回答里交替出现的思考、步骤与中间说明合成一行可展开的
// "处理过程 · N 步 · 用时 X 秒"，回答在它下面。桌面、手机与任务详情共用；只产出业务数据，不含界面文案。
import { type ChatEntry, isTerminalTaskState, taskStateKey } from './assistantThread.ts'
import { isFailedStep, isFoldableStep } from './assistantThreadSteps.ts'

export { commandSummary } from './assistantThreadCommand.ts'

export type ProcessItem =
  /** 一个回合的思考（assistant 条目上的 thinking）。 */
  | { kind: 'thinking'; entry: ChatEntry }
  /** 之后还有回答的中间说明（"我先查一下…"）。 */
  | { kind: 'text'; entry: ChatEntry }
  /** 一次工具调用。 */
  | { kind: 'step'; entry: ChatEntry }

export interface ProcessGroup {
  kind: 'process'
  id: string
  taskId: string
  /** 按时间顺序的思考、中间说明与步骤。 */
  items: ProcessItem[]
  /** 其中的步骤（工具调用）。 */
  steps: ChatEntry[]
  /** 同一任务里最新的一段（只有它可能显示 "正在处理"）。 */
  latest?: boolean
  /** 这段处理之后已经开始输出最终回答：处理过程已经完成，状态不再显示 "正在想下一步"。 */
  answering?: boolean
}

export type ProcessThreadItem = { kind: 'entry'; entry: ChatEntry } | ProcessGroup

const hasThinking = (e: ChatEntry) =>
  e.kind === 'assistant' && ((e.thinking ?? '') !== '' || e.thinkingTruncated === true)
const hasText = (e: ChatEntry) => (e.text ?? '').trim() !== ''

/** 去掉思考字段：回答本身只显示正文（思考已归入处理过程）。 */
function withoutThinking(e: ChatEntry): ChatEntry {
  const { thinking: _t, thinkingStartedAt: _s, thinkingEndedAt: _e, thinkingTruncated: _x, ...rest } = e
  return rest
}

/**
 * 需要员工处理或是一轮结论的条目：结束当前这段处理过程（之后的步骤另起一行）。
 * 其余提示（已记住、按规则自动执行、读过外部内容、本轮重试、已停止）不打断处理过程。
 */
function closesProcess(e: ChatEntry): boolean {
  if (e.kind === 'user' || e.kind === 'question' || e.kind === 'result') return true
  if (e.kind === 'tool') return !!e.browser?.connect
  if (e.kind === 'notice')
    return e.noticeCode === 'waiting_approval' || e.noticeCode === 'blocked' || e.noticeCode === 'failed'
  return false
}

/**
 * 把对话条目分成 "条目" 与 "处理过程"：
 * - 每个任务最后一段有文字的回复是回答（留在外面，思考归入处理过程），更早的回复文字是中间说明；
 *   还没写出文字就被停止的回复也留在外面（显示 "已停止"）；
 * - 思考、中间说明、可折叠的步骤并入同一任务当前这段处理过程；处理过程放在本段回答之前；
 * - 计划卡放在处理过程上方，不把它切成两段；需要员工处理的卡片结束这一段。
 */
export function groupProcess(entries: readonly ChatEntry[]): ProcessThreadItem[] {
  const answerOf = new Map<string, string>()
  for (const e of entries) if (e.kind === 'assistant' && hasText(e)) answerOf.set(e.taskId, e.id)
  // 还没写出文字就被停止（只有思考）：这条回复留在外面显示 "已停止"，否则停止后什么都看不到
  for (const e of entries)
    if (e.kind === 'assistant' && e.stopped && !hasText(e) && !answerOf.has(e.taskId)) answerOf.set(e.taskId, e.id)
  const out: ProcessThreadItem[] = []
  const open = new Map<string, ProcessGroup>()
  /** 每个任务当前这段的起点（之后出现的回答，处理过程要排在它前面）。 */
  const segStart = new Map<string, ProcessThreadItem | undefined>()

  const groupFor = (taskId: string, firstId: string): ProcessGroup => {
    const g = open.get(taskId)
    if (g) return g
    const created: ProcessGroup = { kind: 'process', id: `process-${firstId}`, taskId, items: [], steps: [] }
    open.set(taskId, created)
    // 本段已经有回答（回答之后才交付文件等）：处理过程插到回答前面
    const start = segStart.get(taskId)
    const from = start ? out.indexOf(start) + 1 : 0
    const at = out.findIndex(
      (x, i) =>
        i >= from &&
        x.kind === 'entry' &&
        x.entry.taskId === taskId &&
        (x.entry.kind === 'assistant' || x.entry.kind === 'result'),
    )
    if (at >= 0) out.splice(at, 0, created)
    else out.push(created)
    return created
  }

  for (const e of entries) {
    if (e.kind === 'assistant') {
      const answer = answerOf.get(e.taskId) === e.id
      if (hasThinking(e)) groupFor(e.taskId, e.id).items.push({ kind: 'thinking', entry: e })
      if (!hasText(e) && !answer) continue
      if (answer) {
        const g = open.get(e.taskId)
        if (g) g.answering = true
        const item: ProcessThreadItem = { kind: 'entry', entry: hasThinking(e) ? withoutThinking(e) : e }
        out.push(item)
      } else {
        groupFor(e.taskId, e.id).items.push({ kind: 'text', entry: e })
      }
      continue
    }
    if (e.kind === 'tool' && isFoldableStep(e)) {
      const g = groupFor(e.taskId, e.id)
      g.items.push({ kind: 'step', entry: e })
      g.steps.push(e)
      continue
    }
    const item: ProcessThreadItem = { kind: 'entry', entry: e }
    if (e.kind === 'plan') {
      // 计划卡在本段处理过程上方
      const g = open.get(e.taskId)
      const at = g ? out.indexOf(g) : -1
      if (at >= 0) out.splice(at, 0, item)
      else out.push(item)
      continue
    }
    out.push(item)
    if (closesProcess(e)) {
      open.delete(e.taskId)
      segStart.set(e.taskId, item)
    }
  }
  // 同一任务最新的一段
  const seen = new Set<string>()
  for (let i = out.length - 1; i >= 0; i--) {
    const x = out[i] as ProcessThreadItem
    if (x.kind !== 'process' || seen.has(x.taskId)) continue
    seen.add(x.taskId)
    x.latest = true
  }
  return out
}

export type ProcessStatus = 'thinking' | 'running' | 'working' | 'waiting' | 'done' | 'failed' | 'stopped'

export interface ProcessSummary {
  status: ProcessStatus
  /** 步骤数（工具调用；思考与说明不计）。 */
  steps: number
  failed: number
  /** running：正在执行的步骤。 */
  current?: ChatEntry
}

const WORKING = new Set(['queued', 'running'])
const isRunningStep = (s: ChatEntry) => s.toolStatus === undefined || s.toolStatus === 'started'

/**
 * 处理过程的状态（B4、B5：按组内步骤自身的结果计算）：
 * - 任务未结束时：有步骤在跑 → running；有步骤等员工 → waiting；最新一段正在思考 → thinking；
 *   最新一段、任务在执行、步骤都已结束 → working（模型在想下一步）；
 * - 任务结束时还有没跑完的步骤 → stopped；任务失败且有失败的步骤 → failed；其余 → done（停止任务不影响已成功的步骤）。
 * - N3（ADR-373）：任务没有失败时，中间失败的步骤（模型试探后自己换了办法）只记在 failed 里作灰色附注，状态仍是 done；
 *   只有任务失败时处理过程才显示为失败。
 */
export function processSummary(
  g: ProcessGroup,
  taskState: string | undefined,
  opts: { latest?: boolean } = {},
): ProcessSummary {
  const latest = opts.latest ?? g.latest ?? true
  const steps = g.steps.length
  const failed = g.steps.filter(isFailedStep).length
  const terminal = isTerminalTaskState(taskState)
  const running = g.steps.find(isRunningStep)
  if (!terminal) {
    if (running) return { status: 'running', steps, failed, current: running }
    if (g.steps.some((s) => s.toolStatus === 'pending' || s.toolStatus === 'waiting_user'))
      return { status: 'waiting', steps, failed }
    if (g.answering) return { status: 'done', steps, failed }
    if (latest && WORKING.has(taskState ?? '')) {
      const last = g.items.at(-1)
      if (last?.kind === 'thinking' && thinkingRunning(last.entry)) return { status: 'thinking', steps, failed }
      // 回答正在输出：这段处理过程已经结束
      if (last?.kind === 'thinking' && hasText(last.entry)) return { status: 'done', steps, failed }
      return { status: 'working', steps, failed }
    }
  }
  if (terminal && running) return { status: 'stopped', steps, failed }
  if (failed > 0 && taskStateKey(taskState) === 'failed') return { status: 'failed', steps, failed }
  return { status: 'done', steps, failed }
}

const ms = (s: string | undefined): number | undefined => {
  if (!s) return undefined
  const v = Date.parse(s)
  return Number.isFinite(v) ? v : undefined
}

function itemStart(it: ProcessItem): number | undefined {
  return it.kind === 'thinking'
    ? ms(it.entry.thinkingStartedAt)
    : it.kind === 'step'
      ? ms(it.entry.startedAt)
      : undefined
}

function itemEnd(it: ProcessItem): number | undefined {
  if (it.kind === 'thinking') return ms(it.entry.thinkingEndedAt)
  if (it.kind === 'step') return ms(it.entry.endedAt) ?? ms(it.entry.startedAt)
  return undefined
}

/** 处理过程的起止时间与用时（第一项开始到最后一项结束）；没有时间时为空对象。 */
export function processTiming(g: ProcessGroup): { startedAt?: string; endedAt?: string; ms?: number } {
  let start: number | undefined
  let end: number | undefined
  for (const it of g.items) {
    const s = itemStart(it)
    const e = itemEnd(it) ?? s
    if (s !== undefined && (start === undefined || s < start)) start = s
    if (e !== undefined && (end === undefined || e > end)) end = e
  }
  if (start === undefined) return {}
  const out: { startedAt?: string; endedAt?: string; ms?: number } = {
    startedAt: new Date(start).toISOString().replace('.000Z', 'Z'),
  }
  if (end !== undefined) {
    out.endedAt = new Date(end).toISOString().replace('.000Z', 'Z')
    out.ms = Math.max(0, end - start)
  }
  return out
}

/**
 * 第 i 项（思考）的用时：有结束时间用结束时间；没有时用下一项的开始时间；仍在思考时到 now。
 * 不是思考或没有开始时间时返回 undefined。
 */
export function thinkingElapsedMs(g: ProcessGroup, i: number, now: number): number | undefined {
  const it = g.items[i]
  if (it?.kind !== 'thinking') return undefined
  const start = ms(it.entry.thinkingStartedAt)
  if (start === undefined) return undefined
  let end = ms(it.entry.thinkingEndedAt)
  if (end === undefined) {
    for (const next of g.items.slice(i + 1)) {
      end = itemStart(next)
      if (end !== undefined) break
    }
  }
  if (end === undefined) end = it.entry.streaming ? now : start
  return Math.max(0, end - start)
}

/** 思考是否仍在进行（流式中、没有结束时间、还没有正文）。 */
export function thinkingRunning(e: ChatEntry): boolean {
  return e.streaming === true && !e.thinkingEndedAt && !hasText(e)
}
