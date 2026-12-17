import type { DslVersionItem, Migration } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { createConsoleI18n } from '../../../shared/i18n.ts'
import { STEP_KINDS, stepKindLabel, versionRows } from './history.ts'

const mig = (id: string, toVersionNo: number | null, status: Migration['status'] = 'completed'): Migration => ({
  id,
  kind: 'publish',
  status,
  risk: 'low',
  planText: '',
  toVersionNo,
  createdAt: '2026-12-01T00:00:00Z',
})

describe('versionRows（版本历史，第 12.2 节 /versions）', () => {
  const versions: DslVersionItem[] = [
    {
      id: 'v2',
      versionNo: 2,
      status: 'published',
      contentHash: 'h2',
      migrationId: 'mig_b',
      publishedBy: 'u1',
      publishedAt: '2026-12-02T00:00:00Z',
      summary: '本次发布：新增 1 个字段，不影响已有数据。',
    },
    { id: 'v1', versionNo: 1, status: 'superseded', contentHash: 'h1', publishedAt: '2026-12-01T00:00:00Z' },
  ]
  it('按版本号降序，当前版本标记 current，关联发布迁移', () => {
    const rows = versionRows(versions, [mig('mig_b', 2), mig('mig_x', null)])
    expect(rows.map((r) => r.versionNo)).toEqual([2, 1])
    expect(rows[0]?.current).toBe(true)
    expect(rows[1]?.current).toBe(false)
    expect(rows[0]?.migration?.id).toBe('mig_b')
    expect(rows[0]?.summary).toBe('本次发布：新增 1 个字段，不影响已有数据。')
    expect(rows[1]?.migration).toBeUndefined()
  })
  it('发布中的迁移（尚无版本）作为待生效的一行排在最前', () => {
    const rows = versionRows(versions, [mig('mig_c', null, 'running'), mig('mig_b', 2)])
    expect(rows[0]?.versionNo).toBeUndefined()
    expect(rows[0]?.migration?.id).toBe('mig_c')
    expect(rows).toHaveLength(3)
  })
  it('非发布迁移（回收站恢复、清理、修复）不进入版本历史', () => {
    const rows = versionRows(versions, [{ ...mig('mig_r', null, 'running'), kind: 'trash_purge' }])
    expect(rows).toHaveLength(2)
  })
  it('没有 dsl.versions 时（旧后端）由已完成的发布迁移推出版本号', () => {
    const rows = versionRows(undefined, [mig('mig_b', 2), mig('mig_a', 1)])
    expect(rows.map((r) => r.versionNo)).toEqual([2, 1])
    expect(rows[0]?.current).toBe(true)
  })
})

describe('stepKindLabel：迁移步骤显示中文名称', () => {
  it('每个步骤种类都有中文名称', async () => {
    const t = (await createConsoleI18n('zh-CN')).t
    for (const k of STEP_KINDS) {
      const label = stepKindLabel(t, k)
      expect(label, k).not.toBe(k)
      expect(label, k).not.toMatch(/[a-z]_[a-z]/)
    }
    expect(stepKindLabel(t, 'create_table')).toBe('新建数据表')
    expect(stepKindLabel(t, 'unknown_kind')).toBe('unknown_kind')
  })
})
