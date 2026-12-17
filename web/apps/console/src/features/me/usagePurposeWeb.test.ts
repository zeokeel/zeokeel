import { describe, expect, it } from 'vitest'
import { parseUsageFilter } from '../platform-admin/usageReportLogic.ts'
import { purposeKey, USAGE_PURPOSES } from './usageLogic.ts'

// 联网搜索按次计量（ADR-274）：用途 web_search 在 "我的用量" 与管理端用量中可筛选、有业务名称。
describe('用途：联网搜索', () => {
  it('员工用量识别 web_search', () => {
    expect(purposeKey('web_search')).toBe('web_search')
    expect(USAGE_PURPOSES).toContain('web_search')
  })
  it('管理端用量筛选接受 web_search', () => {
    expect(parseUsageFilter(new URLSearchParams('purpose=web_search')).purpose).toBe('web_search')
  })
})

// 会话标题等轻量调用（light，ADR-365）与知识库整理（knowledge，ADR-356）有业务名称，不显示为 "其他"。
describe('用途：轻量调用与知识库整理', () => {
  it('purposeKey 识别 light、knowledge', () => {
    expect(purposeKey('light')).toBe('light')
    expect(purposeKey('knowledge')).toBe('knowledge')
    expect(USAGE_PURPOSES).toContain('light')
    expect(USAGE_PURPOSES).toContain('knowledge')
  })
})
