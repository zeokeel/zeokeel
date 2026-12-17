import { describe, expect, it } from 'vitest'
import { formatDateTime } from './datetime.ts'

// 控制台复用 @zeokeel/ui 的统一日期规则（第 12.7 节）：到分钟，日志可带秒。
describe('formatDateTime', () => {
  it('按本地时区与语言显示，不显示原始 ISO', () => {
    const s = formatDateTime('2026-12-12T02:03:04Z', { locale: 'zh-CN', timeZone: 'Asia/Shanghai' })
    expect(s).toBe('2026/12/12 10:03')
    expect(formatDateTime('2026-12-12T02:03:04Z', { locale: 'zh-CN', timeZone: 'Asia/Shanghai', seconds: true })).toBe(
      '2026/12/12 10:03:04',
    )
  })
  it('空值与无效值', () => {
    expect(formatDateTime(undefined, { locale: 'zh-CN' })).toBe('—')
    expect(formatDateTime('', { locale: 'zh-CN' })).toBe('—')
    expect(formatDateTime('not-a-date', { locale: 'zh-CN' })).toBe('not-a-date')
  })
})
