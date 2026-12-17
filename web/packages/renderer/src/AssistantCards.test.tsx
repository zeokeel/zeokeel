import { describe, expect, it } from 'vitest'
import { AssistantChartCard } from './AssistantCards.tsx'
import { render } from './testing.tsx'

// 图表卡片（ADR-276）：助理整理的数据（present_chart）直接出图；表格类型直接显示表格；注明 "由助理整理"。
const data = {
  categories: ['华东', '华北'],
  series: [{ name: '销售额', values: [1200, 800] as (number | null)[] }],
}

describe('AssistantChartCard', () => {
  it('柱状图：图表容器、切换为表格与复制数据按钮、"由助理整理" 与口径说明', async () => {
    const html = await render(
      <AssistantChartCard
        chart={{ source: 'model', kind: 'bar', title: '各区域销售额', data, unit: '万元', note: '含税' }}
        header="各区域销售额"
      />,
    )
    expect(html).toContain('role="img"')
    expect(html).toContain('aria-label="各区域销售额"')
    expect(html).toContain('切换为表格')
    expect(html).toContain('复制数据')
    expect(html).toContain('由助理整理 · 含税')
    expect(html).toContain('data-kind="bar"')
  })

  it('表格类型直接显示表格（带单位的列名）；手机端不显示复制数据', async () => {
    const html = await render(
      <AssistantChartCard chart={{ source: 'model', kind: 'table', title: '销售', data, unit: '万元' }} compact />,
    )
    expect(html).toContain('销售额（万元）')
    expect(html).toContain('1,200')
    expect(html).not.toContain('复制数据')
    expect(html).not.toContain('切换为图表')
  })
})
