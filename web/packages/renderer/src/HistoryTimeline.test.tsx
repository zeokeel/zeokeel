import { describe, expect, it } from 'vitest'
import { HistoryTimeline } from './HistoryTimeline.tsx'
import { historyItems } from './history.ts'
import type { ObjectSchema } from './schema.ts'
import { render } from './testing.tsx'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    asset: { type: 'string', format: 'uuid', title: '设备', 'x-zeokeel-ref': { object: 'asset' } },
  },
}
const fmt = { locale: 'zh-CN', timeZone: 'Asia/Shanghai', yes: '是', no: '否' }

describe('HistoryTimeline', () => {
  it('新建一行 "创建了记录"（明细折叠）；修改显示引用显示名、人名与格式化时间，不显示 UUID 与系统字段', async () => {
    const items = historyItems(
      [
        {
          id: 'h2',
          at: '2026-12-02T01:00:00Z',
          actor_id: '01a26349-aaaa',
          action: 'update',
          changes: { asset: ['a1', 'a2'], updated_at: ['x', 'y'] },
        },
        {
          id: 'h1',
          at: '2026-12-01T01:00:00Z',
          actor_id: '01a26349-aaaa',
          action: 'create',
          changes: { name: [null, 'A'], owner_id: [null, 'u'] },
        },
      ],
      schema,
    )
    const names = new Map([
      ['01a26349-aaaa', '张三'],
      ['a1', '空压机'],
      ['a2', '冷却塔'],
    ])
    const html = await render(<HistoryTimeline items={items} names={names} fmt={fmt} />)
    expect(html).toContain('创建了记录')
    expect(html).toContain('查看填写的 1 个字段')
    expect(html).not.toContain('— →')
    expect(html).toContain('空压机')
    expect(html).toContain('冷却塔')
    expect(html).toContain('张三')
    expect(html).not.toContain('01a26349')
    expect(html).toContain('2026/12/02 09:00')
    expect(html).not.toContain('updated_at')
    expect(html).not.toContain('owner_id')
  })

  it('没有历史时显示空状态', async () => {
    const html = await render(<HistoryTimeline items={[]} names={new Map()} fmt={fmt} />)
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('还没有变更记录')
  })
})

describe('HistoryTimeline：过账与转换的历史（ADR-065 / 066）', () => {
  it('posting / posting_reverse / conversion / conversion_reverse 显示业务文案', async () => {
    const at = '2026-12-02T01:00:00Z'
    const items = historyItems(
      ['posting', 'posting_reverse', 'conversion', 'conversion_reverse'].map((action, i) => ({
        id: `h${i}`,
        at,
        action,
        changes: { name: ['A', 'B'] },
      })),
      schema,
    )
    const html = await render(<HistoryTimeline items={items} names={new Map()} fmt={fmt} />)
    for (const s of ['过账', '冲销过账', '生成下游单据', '撤销转换']) expect(html).toContain(s)
    expect(html).not.toContain('posting')
  })
})
