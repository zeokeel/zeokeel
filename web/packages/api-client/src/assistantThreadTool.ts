// 工具调用 → 应用里的去处、运行时卡片（记录/列表/图表/文件）、浏览器与记忆工具详情。
import { parseThreadChart, type ThreadChart } from './assistantThreadCards.ts'
import { CAPABILITY_ID_RE } from './assistantThreadTask.ts'
import { isRecord, asString as str } from './json.ts'

// ---------- 工具调用 → 应用里的去处 ----------

/** 对话中可点击跳到应用的去处：对象列表或某条记录（/a/<app>/objects/<object>[/<id>]）。 */
export interface ToolTarget {
  app: string
  object: string
  recordId?: string
}

/** 不是业务对象的能力段（附件、审批、流程、视图、检索、DSL、助手等），不生成 "在应用中打开"。 */
const NON_OBJECT_SEGMENTS = new Set([
  'file',
  'files',
  'approval',
  'flow',
  'view',
  'views',
  'search',
  'dsl',
  'assistant',
  'report',
  'dashboard',
  'role',
  'roles',
  'member',
  'members',
  'app',
])
const RECORD_VERBS = new Set(['get', 'create', 'update', 'delete', 'transition', 'restore'])
const LIST_VERBS = new Set(['query', 'list', 'aggregate', 'export', 'bulk_update', 'bulk_delete', 'import'])

/**
 * 由能力 ID（<app>.<object>.<verb>）推出应用里的去处；平台能力与非对象能力返回 undefined。
 * 记录类动作（get/create/update…）带 recordId 时到记录详情，否则到对象列表。
 */
export function toolTarget(capabilityId: string | undefined, recordId?: string): ToolTarget | undefined {
  const id = capabilityId?.trim()
  if (!id || !CAPABILITY_ID_RE.test(id)) return undefined
  const parts = id.split('.')
  if (parts.length !== 3) return undefined
  const [app, object, verb] = parts as [string, string, string]
  if (app === 'platform' || NON_OBJECT_SEGMENTS.has(object)) return undefined
  if (!RECORD_VERBS.has(verb) && !LIST_VERBS.has(verb)) return undefined
  const rid = recordId?.trim()
  return { app, object, ...(rid && RECORD_VERBS.has(verb) ? { recordId: rid } : {}) }
}

/** 应用站点里的地址。 */
export function toolTargetHref(t: ToolTarget, base = ''): string {
  const p = `${base}/a/${encodeURIComponent(t.app)}/objects/${encodeURIComponent(t.object)}`
  return t.recordId ? `${p}/${encodeURIComponent(t.recordId)}` : p
}

/** 运行时在 tool_result 中给出的卡片（数据不是 HTML，第 20.6.4 节；record / list / chart 见 ADR-275、276）。 */
export interface ThreadCard {
  type: 'record' | 'list' | 'file' | 'chart'
  app?: string
  object?: string
  recordId?: string
  title?: string
  path?: string
  /** record：get / create / update / transition。 */
  verb?: string
  /** list：前 5 条记录 ID、本次返回条数、是否还有更多、查询条件（"在应用中查看全部" 用）。 */
  recordIds?: string[]
  count?: number
  hasMore?: boolean
  filter?: unknown
  search?: string
  /** chart：图表数据。 */
  chart?: ThreadChart
}

/** 浏览器工具（ADR-193）：connect=需要员工连接浏览器；其余为浏览器动作的业务化详情。 */
export interface ThreadBrowserInfo {
  connect?: boolean
  reason?: string
  site?: string
  url?: string
  title?: string
  purpose?: string
  outcome?: string
}

export function parseBrowser(payload: Record<string, unknown>): ThreadBrowserInfo | undefined {
  if (payload.browserConnect === true) {
    const reason = str(payload.reason)?.trim()
    return { connect: true, ...(reason ? { reason } : {}) }
  }
  const raw = payload.browser
  if (!isRecord(raw)) return undefined
  const out: ThreadBrowserInfo = {}
  for (const k of ['site', 'url', 'title', 'purpose', 'outcome'] as const) {
    const v = str(raw[k])?.trim()
    if (v) out[k] = v
  }
  return Object.keys(out).length > 0 ? out : undefined
}

/** 记忆工具（ADR-258、344）：saved=对话中显示「已记住」与撤销；updated=已更新（previous 为旧内容，撤销即恢复）；forgotten=已忘记。 */
export interface ThreadMemoryInfo {
  op: 'saved' | 'updated' | 'forgotten'
  id: string
  content?: string
  previous?: string
  kind?: string
  source?: string
}

export function parseMemory(raw: unknown): ThreadMemoryInfo | undefined {
  if (!isRecord(raw)) return undefined
  const op = str(raw.op)
  const id = str(raw.id)?.trim()
  if ((op !== 'saved' && op !== 'updated' && op !== 'forgotten') || !id) return undefined
  const out: ThreadMemoryInfo = { op, id }
  for (const k of ['content', 'previous', 'kind', 'source'] as const) {
    const v = str(raw[k])?.trim()
    if (v) out[k] = v
  }
  return out
}

export function parseCard(raw: unknown): ThreadCard | undefined {
  if (!isRecord(raw)) return undefined
  const type = str(raw.type)
  if (type !== 'record' && type !== 'list' && type !== 'file' && type !== 'chart') return undefined
  const out: ThreadCard = { type }
  for (const k of ['app', 'object', 'recordId', 'title', 'path', 'verb', 'search'] as const) {
    const v = str(raw[k])?.trim()
    if (v) out[k] = v
  }
  if (type === 'list') {
    out.recordIds = Array.isArray(raw.recordIds)
      ? raw.recordIds.flatMap((x) => (typeof x === 'string' && x.trim() ? [x.trim()] : [])).slice(0, 5)
      : []
    if (typeof raw.count === 'number') out.count = raw.count
    if (raw.hasMore === true) out.hasMore = true
    if (raw.filter !== undefined && raw.filter !== null) out.filter = raw.filter
  }
  if (type === 'chart') {
    const chart = parseThreadChart(raw)
    if (!chart) return undefined
    delete out.title
    out.chart = chart
  }
  return out
}
