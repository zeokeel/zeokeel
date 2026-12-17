// View(gantt) 的时间轴计算（规格第 5.11 节、第 12.3.2 节，ADR-088）。日期为 YYYY-MM-DD，按日历日计算；
// datetime 字段按应用时区取当地日期显示，拖动改期时按整天平移原时刻。
import { startOfDay } from './calendar.ts'
import { localDate } from './date.ts'
import { idOf } from './ids.ts'
import { fieldsOf, inferLogicalType, type ObjectSchema } from './schema.ts'

export type GanttScale = 'day' | 'week' | 'month'

/** DSL View.spec.gantt。 */
export interface GanttSpec {
  startField: string
  endField: string
  titleField?: string
  /** percent（0–1）或 integer（0–100）。 */
  progressField?: string
  /** 同对象 multiref：前置任务。 */
  dependsOnField?: string
  /** 同对象 ref：上级任务（左侧缩进成树）。 */
  parentField?: string
  groupBy?: string
  scale?: GanttScale
}

/** 每天的像素宽度。 */
export const DAY_WIDTH: Readonly<Record<GanttScale, number>> = { day: 36, week: 14, month: 4 }
/** 一次最多显示的任务数。 */
export const GANTT_LIMIT = 500

const DAY_MS = 86_400_000
const parse = (s: string): number => {
  const [y = 0, m = 1, d = 1] = s.split('-').map(Number)
  return Date.UTC(y, m - 1, d)
}
const fmt = (ms: number): string => new Date(ms).toISOString().slice(0, 10)
export const addDays = (s: string, n: number): string => fmt(parse(s) + n * DAY_MS)
/** daysBetween：b - a 的天数。 */
export const daysBetween = (a: string, b: string): number => Math.round((parse(b) - parse(a)) / DAY_MS)
const mondayOf = (s: string): string => addDays(s, -((new Date(parse(s)).getUTCDay() + 6) % 7))
const addMonths = (s: string, n: number): string => {
  const d = new Date(parse(s))
  const day = d.getUTCDate()
  const t = new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + n, 1))
  const last = new Date(Date.UTC(t.getUTCFullYear(), t.getUTCMonth() + 1, 0)).getUTCDate()
  t.setUTCDate(Math.min(day, last))
  return fmt(t.getTime())
}

export interface GanttWindow {
  /** 首日（含）。 */
  start: string
  /** 末日（含）。 */
  end: string
  days: number
}

/** ganttWindow：可视时间窗。按天 5 周、按周 16 周（都从周一开始，锚点前留一段），按月 7 个月（从上个月 1 日开始）。 */
export function ganttWindow(scale: GanttScale, anchor: string): GanttWindow {
  let start: string
  let end: string
  if (scale === 'month') {
    start = addMonths(`${anchor.slice(0, 7)}-01`, -1)
    end = addDays(addMonths(start, 7), -1)
  } else {
    const weeks = scale === 'day' ? 5 : 16
    start = addDays(mondayOf(anchor), scale === 'day' ? -7 : -14)
    end = addDays(start, weeks * 7 - 1)
  }
  return { start, end, days: daysBetween(start, end) + 1 }
}

/** shiftGanttAnchor：前后翻页（按天两周、按周八周、按月三个月）。 */
export function shiftGanttAnchor(scale: GanttScale, anchor: string, n: number): string {
  if (scale === 'month') return addMonths(anchor, 3 * n)
  return addDays(anchor, (scale === 'day' ? 14 : 56) * n)
}

const isDatetime = (schema: ObjectSchema, field: string): boolean => {
  const s = schema.properties?.[field]
  return !!s && inferLogicalType(s) === 'datetime'
}

/** ganttFilter：与时间窗相交的任务（开始 ≤ 窗口末日 且 结束 ≥ 窗口首日），与视图过滤 and 合并。 */
export function ganttFilter(
  spec: Pick<GanttSpec, 'startField' | 'endField'>,
  w: GanttWindow,
  schema: ObjectSchema,
  timeZone: string,
  base?: unknown,
): unknown {
  const lastValue = isDatetime(schema, spec.startField)
    ? new Date(startOfDay(addDays(w.end, 1), timeZone) - 1).toISOString()
    : w.end
  const firstValue = isDatetime(schema, spec.endField) ? new Date(startOfDay(w.start, timeZone)).toISOString() : w.start
  return {
    and: [
      ...(base ? [base] : []),
      { field: spec.startField, op: 'lte', value: lastValue },
      { field: spec.endField, op: 'gte', value: firstValue },
    ],
  }
}

export interface GanttTick {
  day: string
  x: number
  width: number
  label: string
  /** 月初（按天、按周）或年初（按月）：刻度线加深并在上方标出月份 / 年份。 */
  major: boolean
  weekend: boolean
}

/** ganttTicks：时间轴刻度（按天每天、按周每周一、按月每月 1 日）。 */
export function ganttTicks(scale: GanttScale, w: GanttWindow, locale: string): GanttTick[] {
  const px = DAY_WIDTH[scale]
  const out: GanttTick[] = []
  const md = new Intl.DateTimeFormat(locale, { month: 'numeric', day: 'numeric', timeZone: 'UTC' })
  const mon = new Intl.DateTimeFormat(locale, { month: 'short', timeZone: 'UTC' })
  let day = w.start
  while (day <= w.end) {
    const next = scale === 'day' ? addDays(day, 1) : scale === 'week' ? addDays(day, 7) : addMonths(day, 1)
    const d = new Date(parse(day))
    const x = daysBetween(w.start, day) * px
    const width = Math.min(daysBetween(day, next), daysBetween(day, w.end) + 1) * px
    out.push({
      day,
      x,
      width,
      label: scale === 'day' ? String(d.getUTCDate()) : scale === 'week' ? md.format(d) : mon.format(d),
      major: scale === 'month' ? d.getUTCMonth() === 0 : d.getUTCDate() === 1,
      weekend: scale === 'day' && (d.getUTCDay() === 0 || d.getUTCDay() === 6),
    })
    day = next
  }
  return out
}

/** ganttMonths：时间轴上方的月份（按月刻度时为年份）分段。 */
export function ganttBands(
  scale: GanttScale,
  w: GanttWindow,
  locale: string,
): { x: number; width: number; label: string }[] {
  const px = DAY_WIDTH[scale]
  const opts: Intl.DateTimeFormatOptions =
    scale === 'month' ? { year: 'numeric', timeZone: 'UTC' } : { year: 'numeric', month: 'long', timeZone: 'UTC' }
  const f = new Intl.DateTimeFormat(locale, opts)
  const out: { x: number; width: number; label: string }[] = []
  let day = w.start
  while (day <= w.end) {
    const d = new Date(parse(day))
    const next =
      scale === 'month'
        ? fmt(Date.UTC(d.getUTCFullYear() + 1, 0, 1))
        : fmt(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + 1, 1))
    const endDay = next > w.end ? addDays(w.end, 1) : next
    out.push({ x: daysBetween(w.start, day) * px, width: daysBetween(day, endDay) * px, label: f.format(d) })
    day = next
  }
  return out
}

/** normalizeProgress：进度换算为 0–1（percent 字段本身为 0–1，integer 字段为 0–100）。 */
export function normalizeProgress(v: unknown, type: string | undefined): number | undefined {
  const n = typeof v === 'number' ? v : typeof v === 'string' && v.trim() !== '' ? Number(v) : Number.NaN
  if (!Number.isFinite(n)) return undefined
  const r = type === 'integer' ? n / 100 : n
  return Math.min(1, Math.max(0, r))
}

export interface GanttTask {
  id: string
  title: string
  start: string
  end: string
  depth: number
  progress?: number
  dependsOn: string[]
  hasChildren: boolean
  row: Record<string, unknown>
}

function titleOf(r: Record<string, unknown>, field: string | undefined): string {
  const v = field ? r[field] : undefined
  if (v === undefined || v === null || v === '') return String(r.id)
  if (typeof v === 'object' && !Array.isArray(v)) {
    const o = v as { id?: unknown; title?: unknown }
    return typeof o.title === 'string' ? o.title : String(o.id ?? r.id)
  }
  return String(v)
}

/**
 * ganttLayout：记录 → 任务行。按 parentField 缩进成树（上级不在结果中的作为根），同级按开始日期、标题排序；
 * 没有开始日期的记录不显示；没有结束日期或结束早于开始时按一天显示。
 */
export function ganttLayout(
  rows: readonly Record<string, unknown>[],
  spec: GanttSpec,
  schema: ObjectSchema,
  timeZone: string,
): GanttTask[] {
  const sDt = isDatetime(schema, spec.startField)
  const eDt = isDatetime(schema, spec.endField)
  const pType = spec.progressField ? schema.properties?.[spec.progressField] : undefined
  const progressType = pType ? inferLogicalType(pType) : undefined
  const tasks = new Map<string, GanttTask & { parent?: string }>()
  for (const r of rows) {
    const id = idOf(r.id)
    const start = localDate(r[spec.startField], sDt, timeZone)
    if (!id || !start) continue
    let end = localDate(r[spec.endField], eDt, timeZone) ?? start
    if (end < start) end = start
    const deps = spec.dependsOnField ? r[spec.dependsOnField] : undefined
    const t: GanttTask & { parent?: string } = {
      id,
      title: titleOf(r, spec.titleField),
      start,
      end,
      depth: 0,
      dependsOn: Array.isArray(deps) ? deps.map(idOf).filter((x): x is string => !!x) : [],
      hasChildren: false,
      row: r,
    }
    const p = spec.progressField ? normalizeProgress(r[spec.progressField], progressType) : undefined
    if (p !== undefined) t.progress = p
    const parent = spec.parentField ? idOf(r[spec.parentField]) : undefined
    if (parent && parent !== id) t.parent = parent
    tasks.set(id, t)
  }
  const children = new Map<string | undefined, (GanttTask & { parent?: string })[]>()
  for (const t of tasks.values()) {
    const key = t.parent && tasks.has(t.parent) ? t.parent : undefined
    const list = children.get(key) ?? []
    list.push(t)
    children.set(key, list)
  }
  const out: GanttTask[] = []
  const seen = new Set<string>()
  const walk = (key: string | undefined, depth: number) => {
    const list = (children.get(key) ?? []).sort((a, b) =>
      a.start === b.start ? a.title.localeCompare(b.title) : a.start < b.start ? -1 : 1,
    )
    for (const t of list) {
      if (seen.has(t.id)) continue
      seen.add(t.id)
      const { parent: _p, ...task } = t
      task.depth = depth
      task.hasChildren = (children.get(t.id) ?? []).length > 0
      out.push(task)
      walk(t.id, depth + 1)
    }
  }
  walk(undefined, 0)
  return out
}

/** barGeometry：条形在时间轴上的位置（结束日含当天）。 */
export function barGeometry(t: Pick<GanttTask, 'start' | 'end'>, w: GanttWindow, scale: GanttScale) {
  const px = DAY_WIDTH[scale]
  return { x: daysBetween(w.start, t.start) * px, width: (daysBetween(t.start, t.end) + 1) * px }
}

export type Point = [number, number]
const STUB = 8

/**
 * dependencyPath：依赖线的折线（前置任务末端 → 后继任务开始）。后继开始得足够晚时走 "右-下-右"，
 * 否则先下到两行之间再折回左侧，避免穿过条形。
 */
export function dependencyPath(
  from: { x: number; width: number; row: number },
  to: { x: number; width: number; row: number },
  rowHeight: number,
): Point[] {
  const x1 = from.x + from.width
  const y1 = from.row * rowHeight + rowHeight / 2
  const x2 = to.x
  const y2 = to.row * rowHeight + rowHeight / 2
  if (x2 >= x1 + STUB * 2) {
    const mid = x1 + STUB
    return [
      [x1, y1],
      [mid, y1],
      [mid, y2],
      [x2, y2],
    ]
  }
  const between = (to.row > from.row ? to.row : from.row + 1) * rowHeight
  const yb = to.row > from.row ? between : from.row * rowHeight
  return [
    [x1, y1],
    [x1 + STUB, y1],
    [x1 + STUB, yb],
    [x2 - STUB, yb],
    [x2 - STUB, y2],
    [x2, y2],
  ]
}

/** dragDays：拖动距离换算为天数（四舍五入）。 */
export function dragDays(dx: number, scale: GanttScale): number {
  return Math.round(dx / DAY_WIDTH[scale]) || 0
}

const shiftValue = (v: unknown, days: number, datetime: boolean): unknown => {
  if (typeof v !== 'string' || v === '') return v
  if (datetime) return new Date(new Date(v).getTime() + days * DAY_MS).toISOString()
  return addDays(v.slice(0, 10), days)
}

/**
 * rescheduleArgs：拖动后 <obj>.update 的参数。move 平移开始与结束；end 只改结束（不早于开始）。
 * 没有变化时返回 undefined。
 */
export function rescheduleArgs(
  row: Record<string, unknown>,
  spec: Pick<GanttSpec, 'startField' | 'endField'>,
  schema: ObjectSchema,
  mode: 'move' | 'end',
  days: number,
): Record<string, unknown> | undefined {
  if (days === 0) return undefined
  const sDt = isDatetime(schema, spec.startField)
  const eDt = isDatetime(schema, spec.endField)
  const out: Record<string, unknown> = { id: row.id }
  if (row.row_version !== undefined) out.row_version = row.row_version
  if (mode === 'move') {
    out[spec.startField] = shiftValue(row[spec.startField], days, sDt)
    const end = row[spec.endField] ?? row[spec.startField]
    out[spec.endField] = shiftValue(end, days, eDt)
    return out
  }
  const end = row[spec.endField] ?? row[spec.startField]
  let next = shiftValue(end, days, eDt)
  const start = row[spec.startField]
  if (typeof next === 'string' && typeof start === 'string') {
    const n: string = next
    const startDay = start.slice(0, 10)
    if (!eDt && n < startDay) next = startDay
    if (eDt && sDt && new Date(n).getTime() < new Date(start).getTime()) next = new Date(start).toISOString()
  }
  if (next === end) return undefined
  out[spec.endField] = next
  return out
}

/** 甘特图的一行：分组头或任务。 */
export type GanttLine =
  | { kind: 'group'; key: string; label: string; count: number; collapsed: boolean }
  | { kind: 'task'; task: GanttTask }

const NO_GROUP = '\u0000'

/**
 * ganttLines：按 groupBy 字段分组（关联、人员、部门取标题，枚举取选项标题），组按显示名排序、空值在最后，
 * 组内保持 ganttLayout 的顺序；折叠的组只保留组头。未分组时每个任务一行。
 */
export function ganttLines(
  tasks: readonly GanttTask[],
  groupBy: string | undefined,
  schema: ObjectSchema,
  collapsed: ReadonlySet<string>,
  emptyLabel: string,
  locale = 'zh-CN',
): GanttLine[] {
  if (!groupBy) return tasks.map((task) => ({ kind: 'task', task }))
  const options = fieldsOf(schema).find((f) => f.name === groupBy)?.options ?? []
  const groups = new Map<string, { label: string; tasks: GanttTask[] }>()
  for (const task of tasks) {
    const v = task.row[groupBy]
    let key = NO_GROUP
    let label = emptyLabel
    if (v && typeof v === 'object' && !Array.isArray(v) && 'id' in v) {
      const o = v as { id: unknown; title?: unknown }
      key = String(o.id)
      label = typeof o.title === 'string' && o.title ? o.title : key
    } else if (v !== null && v !== undefined && v !== '') {
      key = String(v)
      label = options.find((x) => x.value === key)?.title ?? key
    }
    const g = groups.get(key) ?? { label, tasks: [] }
    g.tasks.push(task)
    groups.set(key, g)
  }
  const sorted = [...groups].sort(([ka, a], [kb, b]) => {
    if (ka === NO_GROUP || kb === NO_GROUP) return ka === kb ? 0 : ka === NO_GROUP ? 1 : -1
    if (options.length > 0) {
      const ia = options.findIndex((x) => x.value === ka)
      const ib = options.findIndex((x) => x.value === kb)
      if (ia !== ib) return ia - ib
    }
    return a.label.localeCompare(b.label, locale)
  })
  const out: GanttLine[] = []
  for (const [key, g] of sorted) {
    const isCollapsed = collapsed.has(key)
    out.push({ kind: 'group', key, label: g.label, count: g.tasks.length, collapsed: isCollapsed })
    if (!isCollapsed) for (const task of g.tasks) out.push({ kind: 'task', task })
  }
  return out
}
