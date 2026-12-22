// 步骤时间线与计划清单（第 21.3.4.3、21.3.4.4 节，ADR-327～330）：桌面工作台、手机端与任务详情共用的步骤口径。
// 只产出业务数据与 i18n 键（assistantSteps.*，packages/i18n），不含界面文案；不出现能力 ID。
import type { ChatEntry } from './assistantThread.ts'
import { commandSummary } from './assistantThreadCommand.ts'
import { isMcpTool } from './assistantThreadMcp.ts'
import { asString, isRecord, asNumber as num } from './json.ts'

// ---------- 计划清单（update_plan，ADR-328） ----------

export type PlanItemStatus = 'pending' | 'in_progress' | 'done'

export interface ThreadPlanItem {
  title: string
  status: PlanItemStatus
}

export interface ThreadPlan {
  items: ThreadPlanItem[]
}

/** 非空白字符串；空白串按缺失处理。 */
const str = (v: unknown): string | undefined => {
  const s = asString(v)
  return s !== undefined && s.trim() !== '' ? s : undefined
}

/** 计划工具与提交结果工具：不作为步骤显示（计划有计划卡，提交结果就是回答本身）。 */
export const PLAN_TOOL = 'update_plan'
export const HIDDEN_STEP_TOOLS: ReadonlySet<string> = new Set([PLAN_TOOL, 'finish'])

/** tool_result.plan → 计划；不合法返回 undefined（空清单合法：撤掉计划）。 */
export function parseThreadPlan(raw: unknown): ThreadPlan | undefined {
  if (!isRecord(raw) || !Array.isArray(raw.items)) return undefined
  const items: ThreadPlanItem[] = []
  for (const it of raw.items) {
    if (!isRecord(it)) continue
    const title = str(it.title)?.trim()
    const status = it.status
    if (!title || (status !== 'pending' && status !== 'in_progress' && status !== 'done')) continue
    items.push({ title, status })
  }
  return { items: items.slice(0, 20) }
}

export interface PlanProgress {
  done: number
  total: number
  current?: string
  complete: boolean
}

export function planProgress(plan: ThreadPlan | undefined): PlanProgress {
  const items = plan?.items ?? []
  const done = items.filter((i) => i.status === 'done').length
  const current = items.find((i) => i.status === 'in_progress')?.title
  return {
    done,
    total: items.length,
    ...(current ? { current } : {}),
    complete: items.length > 0 && done === items.length,
  }
}

// ---------- 命令输出（bash，ADR-329） ----------

export interface ThreadCommandOutput {
  stdout?: string
  stderr?: string
  exitCode?: number
  timedOut?: boolean
  durationMs?: number
  truncated?: boolean
  fullOutput?: string
}

export function parseCommandOutput(raw: unknown): ThreadCommandOutput | undefined {
  if (!isRecord(raw)) return undefined
  const out: ThreadCommandOutput = {}
  const so = typeof raw.stdout === 'string' ? raw.stdout : undefined
  const se = typeof raw.stderr === 'string' ? raw.stderr : undefined
  if (so) out.stdout = so
  if (se) out.stderr = se
  const ec = num(raw.exitCode)
  if (ec !== undefined) out.exitCode = ec
  const d = num(raw.durationMs)
  if (d !== undefined && d >= 0) out.durationMs = d
  if (raw.timedOut === true) out.timedOut = true
  if (raw.truncated === true) out.truncated = true
  const fo = str(raw.fullOutput)
  if (fo) out.fullOutput = fo
  return out
}

/** 输出按行切分（去掉末尾空行），给 "前 N 行 + 展开全部" 用。 */
export function outputLines(text: string | undefined): string[] {
  if (!text) return []
  const lines = text.replace(/\r\n/g, '\n').split('\n')
  while (lines.length > 0 && lines.at(-1) === '') lines.pop()
  return lines
}

/** 命令的第一行（标题后的次要文字）。 */
export function commandHead(cmd: string | undefined, max = 80): string | undefined {
  const first = cmd
    ?.split('\n')
    .map((l) => l.trim())
    .find((l) => l !== '')
  if (!first) return undefined
  return first.length > max ? `${first.slice(0, max)}…` : first
}

// ---------- 步骤分类与业务标题（ADR-327） ----------

export type StepKind =
  | 'command'
  | 'file_read'
  | 'file_write'
  | 'file_search'
  | 'web'
  | 'web_search'
  | 'mcp'
  | 'browser'
  | 'lookup'
  | 'describe'
  | 'ui_meta'
  | 'skill'
  | 'memory'
  | 'card'
  | 'capability'
  | 'other'

const FILE_READ = new Set(['read_file'])
const FILE_WRITE = new Set(['edit_file', 'write_file', 'present_files'])
const FILE_SEARCH = new Set(['list_files', 'search_files'])

export function stepKind(e: ChatEntry): StepKind {
  const id = e.capabilityId ?? ''
  if (id === 'bash') return 'command'
  if (e.file) {
    if (e.file.op === 'read') return 'file_read'
    if (e.file.op === 'edit' || e.file.op === 'write' || e.file.op === 'present') return 'file_write'
    return 'file_search'
  }
  if (FILE_READ.has(id)) return 'file_read'
  if (FILE_WRITE.has(id)) return 'file_write'
  if (FILE_SEARCH.has(id)) return 'file_search'
  if (id === 'web_search') return 'web_search'
  if (e.web || id === 'web_fetch') return 'web'
  if (e.mcp || isMcpTool(id)) return 'mcp'
  if (e.browser || e.browserTool || id.startsWith('browser_')) return 'browser'
  if (id === 'search_capabilities') return 'lookup'
  if (id === 'describe_capability') return 'describe'
  if (id === 'load_skill') return 'skill'
  if (id.startsWith('memory_') || e.memory) return 'memory'
  if (id === 'present_chart' || id === 'present_form') return 'card'
  if (/^[a-z0-9_]+\.ui\.manifest$/.test(id) && !id.startsWith('platform.')) return 'ui_meta'
  if (id.includes('.')) return 'capability'
  return 'other'
}

/** 能力所属应用（<app>.… 且不是平台能力）；用于标题后的 "· 应用名"。 */
export function stepApp(e: ChatEntry): string | undefined {
  const id = e.capabilityId
  if (!id?.includes('.')) return undefined
  const app = id.split('.')[0]
  if (!app || app === 'platform') return undefined
  return app
}

export interface StepLabel {
  /** 模型给出的一句话概括（bash 的 description，ADR-368）：直接显示，不再附命令原文。 */
  text?: string
  /** i18n 键与参数；undefined 时用条目自带的业务标题（文件 / 联网 / 浏览器 / 能力标题）。 */
  key?: string
  params?: Record<string, string | number>
  /** 标题后次要色的补充：命令第一行（code）、应用键（app，界面换成应用名）。 */
  code?: string
  app?: string
}

const RAW_TOOL_NAME_RE = /^[a-z0-9_]+$/
const CJK_RE = /[\u3400-\u9fff]/

/**
 * 工具名按界面语言显示（ADR-503）：平台工具（write_file、browser_open……）的标题缺失、就是工具名本身，
 * 或界面不是中文而后端给的是中文标题时，换成 assistantSteps.tool.<工具> 的业务名（toolName 返回 undefined 表示没有这个工具的业务名）；
 * 应用能力（带 "." 的 ID）的业务名与模型写的说明不动。桌面与手机共用。
 */
export function localizeToolEntry(e: ChatEntry, zh: boolean, toolName: (id: string) => string | undefined): ChatEntry {
  const id = e.capabilityId
  if (e.kind !== 'tool' || !id || id.includes('.')) return e
  const name = toolName(id)
  if (!name) return e
  const title = e.title?.trim()
  const replace = !title || RAW_TOOL_NAME_RE.test(title) || (!zh && CJK_RE.test(title))
  return replace ? { ...e, title: name } : e
}

/** 单步业务标题：内部能力（界面元数据、查找操作）换成业务话术，命令附第一行，应用能力附应用。 */
export function stepLabel(e: ChatEntry): StepLabel {
  switch (stepKind(e)) {
    case 'command': {
      // 优先用模型写的 description；没有时从命令里提取主程序概括；都没有才退回 "运行命令 + 第一行"（ADR-368）
      const desc = e.commandDescription?.trim()
      if (desc) return { text: desc }
      const sum = commandSummary(e.command)
      if (sum) return { key: sum.key, ...(sum.params ? { params: sum.params } : {}) }
      const code = commandHead(e.command)
      return { key: 'assistantSteps.label.command', ...(code ? { code } : {}) }
    }
    case 'lookup':
      return e.query
        ? { key: 'assistantSteps.label.lookupQuery', params: { query: e.query } }
        : { key: 'assistantSteps.label.lookup' }
    case 'describe':
      return { key: 'assistantSteps.label.describe' }
    case 'skill':
      return { key: 'assistantSteps.label.skill' }
    case 'ui_meta': {
      const app = stepApp(e)
      return app ? { key: 'assistantSteps.label.uiMeta', app } : { key: 'assistantSteps.label.uiMetaGeneric' }
    }
    case 'capability': {
      const app = stepApp(e)
      return e.title ? { ...(app ? { app } : {}) } : { key: 'assistantSteps.label.generic', ...(app ? { app } : {}) }
    }
    case 'mcp':
      return e.title ? {} : { key: 'assistantSteps.label.mcp' }
    default:
      return e.title ? {} : { key: 'assistantSteps.label.generic' }
  }
}

// ---------- 状态 ----------

export type StepState = 'running' | 'ok' | 'error' | 'waiting' | 'skipped' | 'stopped' | 'auth'

/**
 * 等员工授权连接器的步骤（未连接 / 授权过期）：不是出错，是中性的 "需要授权"（r7 遗留 2）。
 * 控制台里这一步是等待（waiting_user），微信里直接返回失败；两种都不计入 "其中 N 步出错"。
 */
export function isConnectorAuthStep(e: ChatEntry): boolean {
  const st = e.connector?.status
  return e.toolStatus !== 'ok' && (st === 'not_connected' || st === 'expired')
}

/** 计入 "出错" 的步骤：失败且不是等员工授权。 */
export function isFailedStep(e: ChatEntry): boolean {
  return e.toolStatus === 'error' && !isConnectorAuthStep(e)
}

const TERMINAL = new Set(['done', 'failed', 'cancelled'])

/** 单步显示状态：任务结束后仍未结束的步骤为 "已中断"。 */
export function stepState(e: ChatEntry, taskState?: string): StepState {
  const s = e.toolStatus
  if (s === 'ok') return 'ok'
  if (isConnectorAuthStep(e) && (s === 'error' || s === 'waiting_user')) return 'auth'
  if (s === 'error') return 'error'
  if (s === 'skipped') return 'skipped'
  if (s === 'pending' || s === 'waiting_user') return 'waiting'
  return taskState && TERMINAL.has(taskState) ? 'stopped' : 'running'
}

/** 已用时 / 用时（毫秒）：结束的步骤取 endedAt − startedAt，进行中的取 now − startedAt；时间缺失返回 undefined。 */
export function stepElapsedMs(e: ChatEntry, now: number): number | undefined {
  const start = e.startedAt ? Date.parse(e.startedAt) : Number.NaN
  if (!Number.isFinite(start)) return undefined
  if (e.toolStatus === undefined || e.toolStatus === 'started') return Math.max(0, now - start)
  const end = e.endedAt ? Date.parse(e.endedAt) : Number.NaN
  if (!Number.isFinite(end)) return e.output?.durationMs
  return Math.max(0, end - start)
}

/** 用时文案键：<60 秒 "N 秒"，否则 "M 分 S 秒"。 */
export function elapsedText(ms: number): { key: string; params: Record<string, number> } {
  const sec = Math.floor(ms / 1000)
  if (sec < 60) return { key: 'assistantSteps.elapsed.seconds', params: { value: sec } }
  return { key: 'assistantSteps.elapsed.minutes', params: { m: Math.floor(sec / 60), s: sec % 60 } }
}

// ---------- 分组与摘要 ----------

export type ThreadItem = { kind: 'entry'; entry: ChatEntry } | { kind: 'steps'; id: string; entries: ChatEntry[] }

/** 可并入步骤折叠的条目："去连接浏览器"、可撤销的 "已记住" 需要员工处理或可操作，不并入。 */
export function isFoldableStep(e: ChatEntry): boolean {
  return e.kind === 'tool' && !e.browser?.connect && e.memory?.op !== 'saved' && e.memory?.op !== 'updated'
}

/** 同一任务连续的步骤合为一组（ADR-224）。 */
export function groupThread(entries: readonly ChatEntry[]): ThreadItem[] {
  const out: ThreadItem[] = []
  for (const e of entries) {
    const last = out.at(-1)
    if (isFoldableStep(e)) {
      if (last?.kind === 'steps' && last.entries[0]?.taskId === e.taskId) {
        last.entries.push(e)
        continue
      }
      out.push({ kind: 'steps', id: `steps-${e.id}`, entries: [e] })
      continue
    }
    out.push({ kind: 'entry', entry: e })
  }
  return out
}

export type StepSummaryStatus = 'running' | 'working' | 'waiting' | 'paused' | 'done' | 'failed' | 'stopped'

export interface StepSummary {
  status: StepSummaryStatus
  total: number
  failed: number
  /** 进行中：当前步骤的业务标题。 */
  current?: ChatEntry
}

/**
 * 一组步骤的摘要（ADR-327，ADR-367 修订）：有步骤在跑为 "正在…"；等员工时不带对勾；
 * 其余按组内步骤自身的结果：有失败为 failed，任务结束时仍有没跑完的步骤为 "已中断"，否则为已完成。
 */
export function stepGroupSummary(steps: readonly ChatEntry[], taskState?: string): StepSummary {
  const total = steps.length
  const failed = steps.filter(isFailedStep).length
  const terminal = taskState !== undefined && TERMINAL.has(taskState)
  const running = steps.find((s) => s.toolStatus === undefined || s.toolStatus === 'started')
  if (running && !terminal) return { status: 'running', total, failed, current: running }
  if (steps.some((s) => s.toolStatus === 'pending' || s.toolStatus === 'waiting_user') && !terminal)
    return { status: 'waiting', total, failed }
  if (failed > 0) return { status: 'failed', total, failed }
  // 按组内步骤自身的结果（B4、B5，ADR-367）：任务停止不影响已成功的步骤；运行中已结束的组显示已完成
  if (terminal && running) return { status: 'stopped', total, failed }
  return { status: 'done', total, failed }
}

/** 统一计数口径：显示出来的工具调用数（计划、提交结果不计）。 */
export function countSteps(entries: readonly ChatEntry[], taskId?: string): number {
  return entries.filter((e) => e.kind === 'tool' && (taskId === undefined || e.taskId === taskId)).length
}

// ---------- 连续同类合并 ----------

export interface StepRun {
  id: string
  kind: StepKind
  entries: ChatEntry[]
  /** 合并行的 i18n 键与参数；单条时 undefined（直接显示单步行）。 */
  merged?: { key: string; params: Record<string, string | number> }
}

const MERGE_KEYS: Partial<Record<StepKind, string>> = {
  command: 'assistantSteps.merged.command',
  file_read: 'assistantSteps.merged.fileRead',
  file_write: 'assistantSteps.merged.fileWrite',
  file_search: 'assistantSteps.merged.fileSearch',
  web: 'assistantSteps.merged.web',
  web_search: 'assistantSteps.merged.webSearch',
  lookup: 'assistantSteps.merged.lookup',
  describe: 'assistantSteps.merged.describe',
  ui_meta: 'assistantSteps.merged.uiMeta',
}

function mergeKey(e: ChatEntry): string | undefined {
  // 有失败 / 等待 / 进行中的不与成功的合并（员工要看清哪一步出了问题）
  if (e.toolStatus !== 'ok') return undefined
  if (e.card) return undefined
  const k = stepKind(e)
  if (MERGE_KEYS[k]) return k
  if (k === 'capability' && e.capabilityId && e.title) return `cap:${e.capabilityId}`
  return undefined
}

/** 连续同类达到这个条数才合并（两条照常逐条显示，避免把同一文件的两段读取说成 "2 个文件"）。 */
export const MERGE_MIN = 3

/** 展开后的列表：连续 3 条及以上同类（且都成功）的步骤合为一行，例如 "读取了 3 个文件"、"查询客户 ×3"。 */
export function mergeSteps(steps: readonly ChatEntry[]): StepRun[] {
  const out: StepRun[] = []
  let runKey: string | undefined
  for (const e of steps) {
    const k = mergeKey(e)
    const last = out.at(-1)
    if (k && last && runKey === k) {
      last.entries.push(e)
      continue
    }
    out.push({ id: `run-${e.id}`, kind: stepKind(e), entries: [e] })
    runKey = k
  }
  // 不够条数的合并段拆回逐条
  const split: StepRun[] = []
  for (const r of out) {
    if (r.entries.length >= MERGE_MIN || r.entries.length === 1) split.push(r)
    else for (const e of r.entries) split.push({ id: `run-${e.id}`, kind: stepKind(e), entries: [e] })
  }
  for (const r of split) {
    if (r.entries.length < MERGE_MIN) continue
    const key = MERGE_KEYS[r.kind]
    const first = r.entries[0] as ChatEntry
    r.merged = key
      ? { key, params: { count: r.entries.length } }
      : { key: 'assistantSteps.merged.same', params: { title: first.title ?? '', count: r.entries.length } }
  }
  return split
}

export interface ResolvedStepLabel {
  text?: string
  key?: string
  params: Record<string, string | number>
  code?: string
  /** 标题后 "· 应用名"（只在找到应用显示名时给出，不外露应用键）。 */
  appName?: string
}

/** 把应用键换成显示名；找不到显示名时不外露键（页面结构改为通用说法，能力不附应用）。 */
export function withAppName(l: StepLabel, appName: string | undefined): ResolvedStepLabel {
  const params = { ...(l.params ?? {}) }
  const code = l.code ? { code: l.code } : {}
  if (l.key === 'assistantSteps.label.uiMeta') {
    return appName
      ? { key: l.key, params: { ...params, app: appName }, ...code }
      : { key: 'assistantSteps.label.uiMetaGeneric', params, ...code }
  }
  return {
    ...(l.text ? { text: l.text } : {}),
    ...(l.key ? { key: l.key } : {}),
    params,
    ...code,
    ...(l.app && appName ? { appName } : {}),
  }
}
