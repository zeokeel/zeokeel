import { describe, expect, it } from 'vitest'
import { DetailView } from './DetailView.tsx'
import type { ObjectSchema } from './schema.ts'
import { render } from './testing.tsx'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    note: { type: 'string', title: '备注' },
    contract: { type: 'string', format: 'uuid', title: '合同', 'x-zeokeel-type': 'file' },
  },
}

describe('DetailView（View(detail)：字段区 + 关联 + 历史 + 附件 + 审批，第 12.3.2 节）', () => {
  it('fields 区只显示指定字段', async () => {
    const html = await render(
      <DetailView
        schema={schema}
        record={{ id: 'r1', name: '甲', note: '备注内容', contract: 'f1' }}
        sections={[{ type: 'fields', title: '基本', fields: ['name'] }]}
      />,
    )
    expect(html).toContain('基本')
    expect(html).toContain('甲')
    expect(html).not.toContain('备注内容')
  })

  it('字段区为无边框的描述列表（不是灰底标签格的大网格，ADR-138）', async () => {
    const html = await render(
      <DetailView
        schema={schema}
        record={{ id: 'r1', name: '甲' }}
        sections={[{ type: 'fields', fields: ['name'] }]}
      />,
    )
    expect(html).toContain('data-zk="detail-fields"')
    expect(html).not.toContain('ant-descriptions-bordered')
  })

  it('空字段默认收起为 "另有 N 个空字段"，不满屏显示 "—"（ADR-138）', async () => {
    const html = await render(
      <DetailView
        schema={schema}
        record={{ id: 'r1', name: '甲' }}
        sections={[{ type: 'fields', fields: ['name', 'note'] }]}
      />,
    )
    expect(html).toContain('另有 1 个空字段')
    expect(html).not.toContain('备注')
    expect(html).not.toContain('—')
  })

  it('没有空字段时不显示展开入口', async () => {
    const html = await render(
      <DetailView
        schema={schema}
        record={{ id: 'r1', name: '甲', note: '有' }}
        sections={[{ type: 'fields', fields: ['name', 'note'] }]}
      />,
    )
    expect(html).not.toContain('空字段')
  })

  it('其他区块通过插槽渲染，标题使用默认文案', async () => {
    const html = await render(
      <DetailView
        schema={schema}
        record={{ id: 'r1', name: '甲' }}
        sections={[
          { type: 'fields' },
          { type: 'history' },
          { type: 'approvals' },
          { type: 'related', relation: 'lines' },
        ]}
        renderSection={(s) => <div data-slot={s.type}>{s.type}</div>}
      />,
    )
    expect(html).toContain('变更历史')
    expect(html).toContain('审批记录')
    expect(html).toContain('data-slot="history"')
    expect(html).toContain('data-slot="related"')
  })
})
