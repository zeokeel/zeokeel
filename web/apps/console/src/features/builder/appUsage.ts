import type { AppUsageOutput } from '@zeokeel/api-client'

/** 近 7 天活跃与上一个 7 天相比：差值与百分比（上期为 0 时不给百分比）。 */
export function trendOf(cur: number, prev: number): { delta: number; pct: number | undefined } {
  return { delta: cur - prev, pct: prev > 0 ? Math.round(((cur - prev) / prev) * 100) : undefined }
}

/** 失败率显示为百分比，保留到 0.1%。 */
export function failurePct(rate: number): string {
  const v = Math.round(rate * 1000) / 10
  return `${v}%`
}

/** 迷你柱状图的柱高：按最大值归一到 max 像素；非零值至少 1 像素可见。 */
export function barHeights(values: readonly number[], max: number): number[] {
  const top = Math.max(0, ...values)
  if (top <= 0) return values.map(() => 0)
  return values.map((v) => (v <= 0 ? 0 : Math.max(1, Math.round((v / top) * max))))
}

/** 是否已有任何使用（全为零时显示 "还没有人使用" 的空状态）。 */
export function hasAnyUsage(d: AppUsageOutput): boolean {
  return (
    (d.activity?.active30 ?? 0) > 0 ||
    (d.assistant?.calls30 ?? 0) > 0 ||
    (d.approvals?.open ?? 0) > 0 ||
    (d.data?.new30 ?? 0) > 0 ||
    (d.data?.objects.some((o) => o.total > 0) ?? false) ||
    (d.errors?.count7 ?? 0) > 0
  )
}

export const appUsageKey = (app: string) => ['platform.app.usage', app] as const
