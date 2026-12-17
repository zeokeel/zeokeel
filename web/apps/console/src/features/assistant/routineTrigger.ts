// 定时任务 "触发方式"（第 21.13.2 节，ADR-284～286）的纯逻辑：表单 ⇄ trigger、条件行 ⇄ 第 7.2.1 节 filter、业务显示名。
import type {
  RoutineRecordEvent as RecordEventKind,
  Routine,
  RoutineTrigger,
  RoutineTriggerLabels,
} from '@zeokeel/api-client'
import { buildFilter, type FieldMeta, type FilterOp, type FilterRow } from '@zeokeel/renderer'

export type TriggerMode = 'schedule' | 'event'
export type EventKind = 'record' | 'date' | 'todo'
export type TodoSource = '' | 'approval' | 'cc' | 'external'

export interface TriggerForm {
  mode: TriggerMode
  eventKind: EventKind
  app: string
  object: string
  events: readonly RecordEventKind[]
  /** 只在这些字段变化时（仅 "修改"）。 */
  fields: string[]
  conditions: FilterRow[]
  dateField: string
  daysBefore: number
  todoSource: TodoSource
  perRecordDaily: number
}

export const EVENT_KINDS: EventKind[] = ['record', 'date', 'todo']
export const RECORD_EVENTS: RecordEventKind[] = ['created', 'updated', 'transitioned']
export const TODO_SOURCES: TodoSource[] = ['', 'approval', 'cc', 'external']
export const DAYS_BEFORE = [0, 1, 2, 3, 5, 7, 10, 14, 15, 30, 60, 90]
export const PER_RECORD_DAILY = [1, 2, 3, 5, 10]
export const MAX_CONDITIONS = 10

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)

/** filter → 条件行：只还原 "单个条件" 或 "and 的单层条件"；其他结构（or / not / 嵌套）返回空（编辑时提示重新设置）。 */
export function rowsFromFilter(filter: unknown): FilterRow[] {
  if (!isObj(filter)) return []
  const leaf = (n: unknown): FilterRow | undefined =>
    isObj(n) && typeof n.field === 'string' && typeof n.op === 'string'
      ? { field: n.field, op: n.op as FilterOp, value: n.value }
      : undefined
  if ('and' in filter) {
    const list = Array.isArray(filter.and) ? filter.and.map(leaf) : []
    return list.every((x) => x !== undefined) ? (list as FilterRow[]) : []
  }
  const one = leaf(filter)
  return one ? [one] : []
}

/** 定时任务 → 表单（缺省：按时间；事件触发的缺省为 "记录新建"、提前 7 天、每天最多 1 次）。 */
export function triggerFormFrom(r: Pick<Routine, 'trigger' | 'perRecordDaily'> | undefined): TriggerForm {
  const tr = r?.trigger
  const kind = tr?.kind
  return {
    mode: kind && kind !== 'schedule' ? 'event' : 'schedule',
    eventKind: kind === 'date' || kind === 'todo' ? kind : 'record',
    app: tr?.app ?? '',
    object: tr?.object ?? '',
    events: tr?.events && tr.events.length > 0 ? [...tr.events] : ['created'],
    fields: tr?.fields ? [...tr.fields] : [],
    conditions: rowsFromFilter(tr?.filter),
    dateField: tr?.field ?? '',
    daysBefore: tr?.daysBefore ?? 7,
    todoSource: (tr?.source ?? '') as TodoSource,
    perRecordDaily: r?.perRecordDaily ?? 1,
  }
}

/** 表单校验，返回出错字段（按时间时总是空）。 */
export function validateTriggerForm(f: TriggerForm): string[] {
  if (f.mode === 'schedule' || f.eventKind === 'todo') return []
  const errs: string[] = []
  if (!f.app) errs.push('app')
  if (!f.object) errs.push('object')
  if (f.eventKind === 'record' && f.events.length === 0) errs.push('events')
  if (f.eventKind === 'date' && !f.dateField) errs.push('dateField')
  return errs
}

/** 可作为 "日期快到时" 的字段（日期 / 日期时间）。 */
export function dateFields(fields: readonly FieldMeta[]): FieldMeta[] {
  return fields.filter((f) => f.type === 'date' || f.type === 'datetime')
}

const showValue = (f: FieldMeta | undefined, v: unknown): string => {
  const one = (x: unknown) => f?.options.find((o) => o.value === String(x))?.title ?? String(x)
  return Array.isArray(v) ? v.map(one).join('、') : one(v)
}

/** 条件行的中文摘要："状态 等于 已签约，且 金额 大于 100000"（空值的行跳过）。 */
export function conditionSummary(
  rows: readonly FilterRow[],
  fields: readonly FieldMeta[],
  opLabel: (op: string) => string,
) {
  const byName = new Map(fields.map((f) => [f.name, f]))
  return rows
    .filter((r) => r.op === 'is_null' || (r.value !== undefined && r.value !== '' && r.value !== null))
    .map((r) => {
      const f = byName.get(r.field)
      const head = `${f?.title ?? r.field} ${opLabel(r.op)}`
      return r.op === 'is_null' ? head : `${head} ${showValue(f, r.value)}`
    })
    .join('，且 ')
}

export interface TriggerContext {
  fields: readonly FieldMeta[]
  opLabel: (op: string) => string
  appTitle?: string
  objectTitle?: string
}

/** 表单 → trigger（按时间时返回 undefined）；附上界面显示名（服务端只用于描述）。 */
export function triggerFromForm(f: TriggerForm, ctx: TriggerContext): RoutineTrigger | undefined {
  if (f.mode === 'schedule') return undefined
  if (f.eventKind === 'todo') return f.todoSource ? { kind: 'todo', source: f.todoSource } : { kind: 'todo' }
  const labels: RoutineTriggerLabels = {}
  if (ctx.appTitle) labels.app = ctx.appTitle
  if (ctx.objectTitle) labels.object = ctx.objectTitle
  const filter = buildFilter({ advanced: f.conditions, fields: ctx.fields })
  const summary = filter ? conditionSummary(f.conditions, ctx.fields, ctx.opLabel) : ''
  const byName = new Map(ctx.fields.map((x) => [x.name, x]))
  if (f.eventKind === 'date') {
    const df = byName.get(f.dateField)
    if (df) labels.field = df.title
    if (summary) labels.filter = summary
    const tr: RoutineTrigger = {
      kind: 'date',
      app: f.app,
      object: f.object,
      field: f.dateField,
      fieldType: df?.type === 'datetime' ? 'datetime' : 'date',
      daysBefore: f.daysBefore,
    }
    if (filter) tr.filter = filter
    tr.labels = labels
    return tr
  }
  const events = RECORD_EVENTS.filter((e) => f.events.includes(e))
  const tr: RoutineTrigger = { kind: 'record', app: f.app, object: f.object, events }
  if (events.includes('updated') && f.fields.length > 0) {
    tr.fields = [...f.fields]
    labels.fields = f.fields.map((n) => byName.get(n)?.title ?? n).join('、')
  }
  if (filter) {
    tr.filter = filter
    labels.filter = summary
  }
  tr.labels = labels
  return tr
}
