import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { LastMigration } from './StudioPages.tsx'

describe('概览 · 正式版的最近迁移（第 12.11.3 节）', () => {
  const m = { id: 'mig_01', status: 'completed', risk: 'low', createdAt: '2026-12-01T08:00:00Z' } as const
  it('状态按中文显示（migration.statusName），风险带 "风险：" 前缀', async () => {
    const html = await renderHtml(<LastMigration app="crm" migration={m} />)
    expect(html).toContain('已完成')
    expect(html).not.toContain('>completed<')
    expect(html).toContain('风险：')
    expect(html).not.toContain('mig_01<')
  })
})
