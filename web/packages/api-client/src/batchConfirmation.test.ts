import { describe, expect, it } from 'vitest'
import { batchCounts, batchPhase, diffSegments, previewNames, toBatchData } from './batchConfirmation.ts'
import { toConfirmationView } from './confirmation.ts'

// 后端 platform.confirmation.view 的批量详情（internal/platform/confirm_batch.go batchView）
const raw = {
  id: 'b1',
  status: 'pending',
  capabilityId: 'platform.batch.connector_send',
  title: '通过飞书发送 3 条消息',
  risk: 'medium',
  expiresAt: '2026-12-16T18:00:00Z',
  kind: 'batch',
  args: {},
  batch: {
    action: '发送',
    total: 3,
    mainContent: '各位好，周五的评审会改到周六。',
    differCount: 1,
    identity: '以你本人的名义发送',
    note: '发出后不能撤回',
    ruleAvailable: true,
    ruleLabel: '飞书 · 张三等 3 人',
    succeeded: 0,
    failed: 0,
    items: [
      { index: 0, target: '张三', content: '各位好，周五的评审会改到周六。', differs: false, status: 'pending' },
      { index: 1, target: '李四', content: '各位好，周五的评审会改到周六。', differs: false, status: 'pending' },
      {
        index: 2,
        target: '王五',
        content: '王五你好，周五的评审会改到周六。',
        differs: true,
        diff: '称呼不同',
        status: 'pending',
      },
    ],
  },
}

describe('批量确认（第 23.5.7.4 节，ADR-388）', () => {
  it('toConfirmationView 带上 kind、批量详情与标题', () => {
    const v = toConfirmationView(raw)
    expect(v.kind).toBe('batch')
    expect(v.capabilityTitle).toBe('通过飞书发送 3 条消息')
    expect(v.batch?.items).toHaveLength(3)
    expect(v.batch?.ruleAvailable).toBe(true)
    expect(toConfirmationView({ ...raw, kind: undefined, batch: undefined }).kind).toBe('single')
    expect(toConfirmationView({ ...raw, decidedVia: 'wechat' }).decidedVia).toBe('wechat')
  })

  it('toBatchData 容错：缺字段时给默认值，动作词默认 "执行"', () => {
    const b = toBatchData({ items: [{ target: 'A', content: 'x' }] })
    expect(b?.action).toBe('执行')
    expect(b?.total).toBe(1)
    expect(b?.items[0]).toMatchObject({ index: 0, status: 'pending', differs: false })
    expect(toBatchData(null)).toBeUndefined()
    expect(toBatchData({ items: 'x' })?.items).toEqual([])
  })

  it('名单只显示前 3 人，其余计数', () => {
    expect(previewNames(['张三', '李四'], 3)).toEqual({ shown: ['张三', '李四'], rest: 0 })
    expect(previewNames(['a', 'b', 'c', 'd', 'e'], 3)).toEqual({ shown: ['a', 'b', 'c'], rest: 2 })
  })

  it('差异：只标出与正文不同的中间部分', () => {
    expect(diffSegments('各位好，周五开会', '王五你好，周五开会')).toEqual([
      { text: '王五你', changed: true },
      { text: '好，周五开会', changed: false },
    ])
    expect(diffSegments('abc', 'abc')).toEqual([{ text: 'abc', changed: false }])
    expect(diffSegments('', 'new')).toEqual([{ text: 'new', changed: true }])
    expect(diffSegments('a1b', 'a22b')).toEqual([
      { text: 'a', changed: false },
      { text: '22', changed: true },
      { text: 'b', changed: false },
    ])
  })

  it('阶段：待决定 / 执行中 / 完成 / 已取消 / 已过期', () => {
    const b = toBatchData(raw.batch)
    if (!b) throw new Error('缺少批量详情')
    const now = new Date('2026-12-16T10:00:00Z')
    expect(batchPhase('pending', '2026-12-16T18:00:00Z', now)).toBe('pending')
    expect(batchPhase('pending', '2026-12-16T09:00:00Z', now)).toBe('expired')
    expect(batchPhase('approved', '', now)).toBe('running')
    expect(batchPhase('executed', '', now)).toBe('done')
    expect(batchPhase('failed', '', now)).toBe('done')
    expect(batchPhase('rejected', '', now)).toBe('rejected')
    expect(batchPhase('expired', '', now)).toBe('expired')
    const running = {
      ...b,
      items: b.items.map((it, i) => ({
        ...it,
        status: i === 0 ? ('done' as const) : i === 1 ? ('failed' as const) : ('pending' as const),
      })),
    }
    expect(batchCounts(running)).toEqual({ finished: 2, succeeded: 1, failed: 1, total: 3 })
  })
})
