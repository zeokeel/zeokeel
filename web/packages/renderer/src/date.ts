// 渲染层日期工具：日期时间字段按用户时区取当地日期（YYYY-MM-DD）与浏览器本地 "今天"。
// 日历视图、甘特图视图与视图模型共用（原先各自在文件内重复实现）。

/**
 * localDate：字段值 → YYYY-MM-DD。
 * datetime 字段按 timeZone 取当地日期（en-CA 输出 YYYY-MM-DD）；纯日期字段直接截前 10 位；空值与非法日期返回 undefined。
 */
export function localDate(v: unknown, datetime: boolean, timeZone: string): string | undefined {
  if (typeof v !== 'string' || v === '') return undefined
  if (!datetime) return v.slice(0, 10)
  const d = new Date(v)
  if (Number.isNaN(d.getTime())) return undefined
  return new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(d)
}

/** localToday：浏览器本地日期的 YYYY-MM-DD（日历 / 甘特图 "今天" 的缺省值；now 可注入便于测试）。 */
export function localToday(now: Date = new Date()): string {
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
}
