import { type DateInput, formatDateTime, useDateTimeFormat } from '@zeokeel/ui'

export { formatDateTime }

/**
 * 按当前语言与浏览器时区格式化时间戳的函数（统一规则见 @zeokeel/ui 的 datetime.ts）：
 * 默认到分钟；seconds 用于运行日志（平台任务、流程运行、审计、入站日志）。
 */
export function useDateTime(opts: { seconds?: boolean } = {}): (v: DateInput) => string {
  const f = useDateTimeFormat()
  return opts.seconds ? f.dateTimeSeconds : f.dateTime
}
