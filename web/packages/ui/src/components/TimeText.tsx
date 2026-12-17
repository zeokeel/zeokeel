import { useTranslation } from '@zeokeel/i18n'
import { useMemo } from 'react'
import {
  browserTimeZone,
  type DateInput,
  type DateTimeOptions,
  EMPTY_TEXT,
  formatDate,
  formatDateTime,
  formatRelative,
} from '../datetime.ts'

export interface DateTimeFormatters {
  /** 绝对日期时间（到分钟）。 */
  dateTime: (v: DateInput) => string
  /** 带秒（运行日志）。 */
  dateTimeSeconds: (v: DateInput) => string
  date: (v: DateInput) => string
  /** 相对时间（一周以内），更早为绝对时间。 */
  relative: (v: DateInput, now?: number) => string
  locale: string
  timeZone: string
}

/** 按当前界面语言与时区格式化日期时间（第 12.7 节）；timeZone 省略时为浏览器时区。 */
export function useDateTimeFormat(timeZone?: string): DateTimeFormatters {
  const { i18n } = useTranslation()
  const locale = i18n.language
  return useMemo(() => {
    const o: DateTimeOptions = { locale, timeZone: timeZone ?? browserTimeZone() }
    return {
      dateTime: (v) => formatDateTime(v, o),
      dateTimeSeconds: (v) => formatDateTime(v, { ...o, seconds: true }),
      date: (v) => formatDate(v, o),
      relative: (v, now) => formatRelative(v, { ...o, now }),
      locale,
      timeZone: o.timeZone as string,
    }
  }, [locale, timeZone])
}

export interface TimeTextProps {
  value: DateInput
  /** 相对时间（动态流用）；悬停显示绝对时间。 */
  relative?: boolean
  /** 只显示日期。 */
  dateOnly?: boolean
  /** 带秒（运行日志）。 */
  seconds?: boolean
  timeZone?: string
  /** 测试用：当前时间。 */
  now?: number
  className?: string
}

/** 日期时间文字：`<time>` 带机器可读值；相对时间悬停显示绝对时间。 */
export function TimeText({ value, relative, dateOnly, seconds, timeZone, now, className }: TimeTextProps) {
  const f = useDateTimeFormat(timeZone)
  const d = value === null || value === undefined || value === '' ? undefined : new Date(value)
  if (!d || Number.isNaN(d.getTime())) return <span className={className}>{d ? String(value) : EMPTY_TEXT}</span>
  const abs = dateOnly ? f.date(d) : seconds ? f.dateTimeSeconds(d) : f.dateTime(d)
  return (
    <time className={className} dateTime={d.toISOString()} title={relative ? abs : undefined}>
      {relative ? f.relative(d, now) : abs}
    </time>
  )
}
