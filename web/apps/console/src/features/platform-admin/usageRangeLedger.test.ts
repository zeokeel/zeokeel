import { describe, expect, it } from 'vitest'
import { reportRange } from './usageReportLogic.ts'

// 报表按整日范围查询（平台时区零点），后端据此读永久日账本（ADR-282）。
describe('reportRange 整日范围', () => {
  // 2026-12-15 10:30（上海）= 02:30Z
  const now = Date.parse('2026-12-15T02:30:00Z')
  it('本月：月初零点到明天零点', () => {
    expect(reportRange('month', now)).toEqual({ from: '2026-11-30T16:00:00.000Z', to: '2026-12-15T16:00:00.000Z' })
  })
  it('近 7 天：今天及前 6 天', () => {
    expect(reportRange('d7', now)).toEqual({ from: '2026-12-08T16:00:00.000Z', to: '2026-12-15T16:00:00.000Z' })
  })
  it('近 30 天：今天及前 29 天', () => {
    expect(reportRange('d30', now).from).toBe('2026-11-15T16:00:00.000Z')
  })
})
