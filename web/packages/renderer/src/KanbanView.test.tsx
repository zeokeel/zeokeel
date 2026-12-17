import { describe, expect, it } from 'vitest'
import { KanbanView } from './KanbanView.tsx'
import type { ObjectSchema } from './schema.ts'
import { render } from './testing.tsx'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    stage: {
      type: 'string',
      title: '阶段',
      oneOf: [
        { const: 'lead', title: '线索' },
        { const: 'won', title: '赢单' },
      ],
    },
    total: { type: 'string', title: '金额', 'x-zeokeel-type': 'money' },
  },
}

describe('KanbanView', () => {
  it('按 enum 分列，卡片显示 card 字段', async () => {
    const html = await render(
      <KanbanView
        schema={schema}
        groupBy="stage"
        card={['name', 'total']}
        rows={[
          { id: 'r1', name: '甲', stage: 'lead', total: '10.00' },
          { id: 'r2', name: '乙', stage: 'won', total: '20.00' },
        ]}
        canMove={() => false}
        onMove={() => {}}
      />,
    )
    expect(html).toContain('线索')
    expect(html).toContain('赢单')
    expect(html).toContain('data-column="lead"')
    expect(html).toContain('data-card="r1"')
    expect(html).toContain('甲')
    expect(html).toContain('10.00')
  })

  it('有可用流转时卡片可拖动', async () => {
    const html = await render(
      <KanbanView
        schema={schema}
        groupBy="stage"
        card={['name']}
        rows={[{ id: 'r1', name: '甲', stage: 'lead' }]}
        canMove={() => true}
        onMove={() => {}}
      />,
    )
    expect(html).toContain('draggable="true"')
  })
})

describe('KanbanView（审计修复）', () => {
  it('卡片不显示空字段的标签；第一项作为卡片标题', async () => {
    const html = await render(
      <KanbanView
        schema={schema}
        groupBy="stage"
        card={['name', 'total']}
        rows={[{ id: 'r1', name: '甲', stage: 'lead', total: null }]}
        canMove={() => false}
        onMove={() => {}}
      />,
    )
    expect(html).toContain('甲')
    expect(html).not.toContain('金额')
    expect(html).not.toContain('名称：')
  })

  it('一列超过 pageSize 时只渲染前 pageSize 张，并显示 "显示更多"；列内滚动', async () => {
    const rows = Array.from({ length: 27 }, (_, i) => ({ id: `r${i}`, name: `卡${i}`, stage: 'lead' }))
    const html = await render(
      <KanbanView
        schema={schema}
        groupBy="stage"
        card={['name']}
        rows={rows}
        pageSize={10}
        canMove={() => false}
        onMove={() => {}}
      />,
    )
    expect(html.match(/data-card="/g)).toHaveLength(10)
    expect(html).toContain('显示更多（还有 17 条）')
    expect(html).toContain('overflow-y:auto')
    expect(html).toContain('>27<')
  })

  it('空列只显示一个简洁的虚线占位（ADR-140），不重复写 "该分组没有记录"', async () => {
    const html = await render(
      <KanbanView schema={schema} groupBy="stage" card={['name']} rows={[]} canMove={() => false} onMove={() => {}} />,
    )
    expect(html).toContain('data-zk="kanban-column-empty"')
    expect(html).toMatch(/data-zk="kanban-column-empty"[^>]*style="[^"]*border:1px dashed/)
    expect(html).not.toContain('>没有记录<')
  })
})
