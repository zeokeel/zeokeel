// 控件值与 JSON 表示之间的转换（第 5.5.4 节）。
import { isRecord } from '@zeokeel/api-client'
import dayjs, { type Dayjs } from 'dayjs'
import customParseFormat from 'dayjs/plugin/customParseFormat.js'

dayjs.extend(customParseFormat)

export type DateKind = 'date' | 'datetime' | 'time'

const FORMAT: Record<DateKind, string> = { date: 'YYYY-MM-DD', datetime: '', time: 'HH:mm:ss' }

/** JSON 值 → 日期控件的 dayjs 值。 */
export function toDateInput(kind: DateKind, v: unknown): Dayjs | undefined {
  if (typeof v !== 'string' || v === '') return undefined
  const d = kind === 'datetime' ? dayjs(v) : dayjs(v, FORMAT[kind], true)
  return d.isValid() ? d : undefined
}

/** 日期控件的 dayjs 值 → JSON 值；datetime 输出 RFC 3339（UTC）。 */
export function fromDateInput(kind: DateKind, d: Dayjs | null): string | undefined {
  if (!d?.isValid()) return undefined
  return kind === 'datetime' ? d.toISOString() : d.format(FORMAT[kind])
}

export type JsonParse = { ok: true; value: Record<string, unknown> | undefined } | { ok: false }

/** JSON 字段的输入文本 → 对象；空文本为 undefined。 */
export function parseJsonInput(text: string): JsonParse {
  if (text.trim() === '') return { ok: true, value: undefined }
  try {
    const v: unknown = JSON.parse(text)
    if (isRecord(v)) return { ok: true, value: v }
    return { ok: false }
  } catch {
    return { ok: false }
  }
}

export function formatJson(v: unknown): string {
  return v === undefined || v === null ? '' : JSON.stringify(v, null, 2)
}

/** 数字输入框的值 → integer 字段；非整数原样交给 ajv 报错。 */
export function fromIntegerInput(v: number | string | null | undefined): number | undefined {
  if (v === null || v === undefined || v === '') return undefined
  const n = typeof v === 'number' ? v : Number(v)
  return Number.isFinite(n) ? n : undefined
}
