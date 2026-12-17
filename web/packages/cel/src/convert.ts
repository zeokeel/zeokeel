// 记录到 CEL 值的转换（规格第 5.5.4 节 "CEL 中的类型" 列、第 5.15.1 节）。

/** 字段的逻辑类型（x-zeokeel-type，第 5.5.4 节）。 */
export type LogicalType =
  | 'text'
  | 'longtext'
  | 'richtext'
  | 'integer'
  | 'decimal'
  | 'money'
  | 'percent'
  | 'boolean'
  | 'date'
  | 'datetime'
  | 'time'
  | 'enum'
  | 'multienum'
  | 'user'
  | 'multiuser'
  | 'department'
  | 'ref'
  | 'multiref'
  | 'file'
  | 'multifile'
  | 'email'
  | 'phone'
  | 'url'
  | 'json'
  | 'autonumber'

export type FieldTypes = Readonly<Record<string, LogicalType>>

// 系统列（第 4.7 节）
const SYSTEM_TYPES: FieldTypes = {
  row_version: 'integer',
  created_at: 'datetime',
  updated_at: 'datetime',
  deleted_at: 'datetime',
}

/** 指定时区中某个时刻的 UTC 偏移（毫秒）。 */
function tzOffset(ms: number, timeZone: string): number {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone,
    hourCycle: 'h23',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }).formatToParts(new Date(ms))
  const get = (t: string): number => Number(parts.find((p) => p.type === t)?.value)
  const asUtc = Date.UTC(get('year'), get('month') - 1, get('day'), get('hour'), get('minute'), get('second'))
  return asUtc - Math.floor(ms / 1000) * 1000
}

/** 时区中某个日历日的当地时刻（msOfDay 为当日 00:00 起的毫秒数）对应的时刻。 */
export function zonedTime(year: number, month: number, day: number, msOfDay: number, timeZone: string): Date {
  const guess = Date.UTC(year, month - 1, day) + msOfDay
  let t = guess - tzOffset(guess, timeZone)
  // 夏令时边界：用求得时刻的偏移再校正一次
  t = guess - tzOffset(t, timeZone)
  return new Date(t)
}

/** 时区中某个日历日 00:00 对应的时刻。 */
export function startOfDay(year: number, month: number, day: number, timeZone: string): Date {
  return zonedTime(year, month, day, 0, timeZone)
}

/** 某个时刻在时区中的日历日。 */
export function calendarDay(d: Date, timeZone: string): { year: number; month: number; day: number } {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).formatToParts(d)
  const get = (t: string): number => Number(parts.find((p) => p.type === t)?.value)
  return { year: get('year'), month: get('month'), day: get('day') }
}

/**
 * toCelValue 把单个字段的 JSON 表示转换为 CEL 值（第 5.5.4 节 "CEL 中的类型" 列）：
 * integer → int（BigInt），decimal / money / percent → double，date → 应用时区当日 00:00 的 timestamp，
 * datetime → timestamp；无法转换时原样返回。
 */
export function toCelValue(type: LogicalType | undefined, v: unknown, timeZone: string): unknown {
  switch (type) {
    case 'integer':
      return typeof v === 'number' && Number.isInteger(v) ? BigInt(v) : v
    case 'decimal':
    case 'money':
    case 'percent':
      if (typeof v === 'bigint') return Number(v)
      return typeof v === 'string' && v.trim() !== '' && Number.isFinite(Number(v)) ? Number(v) : v
    case 'date': {
      const m = typeof v === 'string' ? /^(\d{4})-(\d{2})-(\d{2})$/.exec(v) : null
      return m ? startOfDay(Number(m[1]), Number(m[2]), Number(m[3]), timeZone) : v
    }
    case 'datetime': {
      if (typeof v !== 'string') return v
      const d = new Date(v)
      return Number.isNaN(d.getTime()) ? v : d
    }
    default:
      return v
  }
}

/**
 * toCelRecord 把 JSON 表示的记录转换为 CEL 变量：值为 null / undefined 的字段不出现；
 * integer → int（BigInt），decimal / money → double，date → 应用时区当日 00:00 的 timestamp，datetime → timestamp。
 */
export function toCelRecord(
  record: Readonly<Record<string, unknown>>,
  types: FieldTypes,
  timeZone: string,
): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(record)) {
    if (v === null || v === undefined) continue
    out[k] = toCelValue(types[k] ?? SYSTEM_TYPES[k], v, timeZone)
  }
  return out
}
