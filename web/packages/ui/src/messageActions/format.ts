// 回答操作栏的时间格式（ADR-331）：用时与 "开始 · 完成" 悬停提示。

export type DurationParts =
  | { key: 'seconds'; n: number }
  | { key: 'minutes'; m: number; s: number }
  | { key: 'hours'; h: number; m: number }

export function formatDuration(ms: number): DurationParts {
  const total = Math.max(1, Math.round(ms / 1000))
  if (total < 60) return { key: 'seconds', n: total }
  if (total < 3600) return { key: 'minutes', m: Math.floor(total / 60), s: total % 60 }
  return { key: 'hours', h: Math.floor(total / 3600), m: Math.floor((total % 3600) / 60) }
}

const pad = (n: number) => String(n).padStart(2, '0')
const day = (d: Date) => `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
const clock = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`

/** 本地时间：开始 "MM-DD HH:mm:ss"，完成在同一天时只显示 "HH:mm:ss"。 */
export function formatSpan(startedAt: string, endedAt?: string): { start: string; end?: string } {
  const s = new Date(startedAt)
  if (Number.isNaN(s.getTime())) return { start: '' }
  const start = `${day(s)} ${clock(s)}`
  if (!endedAt) return { start }
  const e = new Date(endedAt)
  if (Number.isNaN(e.getTime())) return { start }
  return { start, end: day(e) === day(s) ? clock(e) : `${day(e)} ${clock(e)}` }
}
