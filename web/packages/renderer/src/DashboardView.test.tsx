import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { DashboardGrid, DashboardWidgetCard } from './DashboardView.tsx'
import type { ObjectSchema } from './schema.ts'
import { render } from './testing.tsx'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    stage: {
      type: 'string',
      title: '阶段',
      oneOf: [
        { const: 'lead', title: '线索' },
        { const: 'won', title: '赢单' },
      ],
    },
    total: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 },
  },
}

const byStage = { groupBy: ['stage'], metrics: [{ fn: 'count', as: 'n' }] }

describe('DashboardWidgetCard', () => {
  it('指标卡显示标题与格式化后的值', async () => {
    const html = await render(
      <DashboardWidgetCard
        schema={schema}
        widget={{ type: 'metric', title: '赢单金额', aggregate: { metrics: [{ fn: 'sum', field: 'total', as: 'a' }] } }}
        result={{ items: [{ a: '1234.5' }] }}
      />,
    )
    expect(html).toContain('赢单金额')
    expect(html).toContain('¥1,234.50')
    expect(html).toContain('data-widget="metric"')
  })

  it('指标卡空值语义（ADR-128）：合计没有记录显示 ¥0.00；平均无法计算显示 — 并说明暂无数据', async () => {
    const sum = await render(
      <DashboardWidgetCard
        schema={schema}
        widget={{ type: 'metric', title: '赢单金额', aggregate: { metrics: [{ fn: 'sum', field: 'total', as: 'a' }] } }}
        result={{ items: [{ a: null }] }}
      />,
    )
    expect(sum).toContain('¥0.00')
    expect(sum).not.toContain('暂无数据')
    const avg = await render(
      <DashboardWidgetCard
        schema={schema}
        widget={{ type: 'metric', title: '平均金额', aggregate: { metrics: [{ fn: 'avg', field: 'total', as: 'a' }] } }}
        result={{ items: [] }}
      />,
    )
    expect(avg).toContain('—')
    expect(avg).toContain('暂无数据')
    expect(avg).toContain('zk-tabular')
  })

  it('柱状图：渲染图表容器（带可访问名称与数据描述）和切换到表格的按钮', async () => {
    const html = await render(
      <DashboardWidgetCard
        schema={schema}
        widget={{ type: 'bar', title: '各阶段商机数', aggregate: byStage }}
        result={{
          items: [
            { stage: 'lead', n: 3 },
            { stage: 'won', n: 5 },
          ],
        }}
      />,
    )
    expect(html).toContain('role="img"')
    expect(html).toContain('aria-label="各阶段商机数"')
    expect(html).toContain('数量：线索 3，赢单 5')
    expect(html).toContain('以表格查看')
  })

  it('饼图与折线图同样渲染图表容器', async () => {
    for (const type of ['pie', 'line'] as const) {
      const html = await render(
        <DashboardWidgetCard
          schema={schema}
          widget={{ type, title: 'T', aggregate: byStage }}
          result={{ items: [{ stage: 'lead', n: 3 }] }}
        />,
      )
      expect(html).toContain('role="img"')
      expect(html).toContain('线索 3')
    }
  })

  it('表格组件显示分组列和指标列', async () => {
    const html = await render(
      <DashboardWidgetCard
        schema={schema}
        widget={{ type: 'table', title: '明细', aggregate: byStage }}
        result={{ items: [{ stage: 'won', n: 5 }] }}
      />,
    )
    expect(html).toContain('阶段')
    expect(html).toContain('数量')
    expect(html).toContain('赢单')
    expect(html).not.toContain('role="img"')
  })

  it('没有数据时显示空状态', async () => {
    const html = await render(
      <DashboardWidgetCard
        schema={schema}
        widget={{ type: 'bar', title: 'T', aggregate: byStage }}
        result={{ items: [] }}
      />,
    )
    expect(html).toContain('统计范围内还没有记录')
  })

  it('503（字段回填中）显示 "计算中"；其他错误显示错误信息', async () => {
    const busy = new ApiError(503, { code: 'unavailable', message: '回填中', retryable: true })
    const html = await render(
      <DashboardWidgetCard schema={schema} widget={{ type: 'bar', title: 'T', aggregate: byStage }} error={busy} />,
    )
    expect(html).toContain('数据计算中')
    const denied = new ApiError(403, { code: 'forbidden', message: '无权读取字段 total', retryable: false })
    const html2 = await render(
      <DashboardWidgetCard schema={schema} widget={{ type: 'bar', title: 'T', aggregate: byStage }} error={denied} />,
    )
    expect(html2).toContain('无权读取字段 total')
  })

  it('aggregate 配置错误时提示而不是崩溃', async () => {
    const html = await render(
      <DashboardWidgetCard
        schema={schema}
        widget={{ type: 'bar', title: 'T', aggregate: {} }}
        result={{ items: [] }}
      />,
    )
    expect(html).toContain('组件配置错误')
  })

  it('加载中显示骨架屏', async () => {
    const html = await render(
      <DashboardWidgetCard schema={schema} widget={{ type: 'bar', title: 'T', aggregate: byStage }} loading />,
    )
    expect(html).toContain('ant-skeleton')
  })
})

describe('DashboardGrid', () => {
  it('按类型使用响应式栅格', async () => {
    const html = await render(
      <DashboardGrid
        widgets={[
          { type: 'metric', title: 'M', aggregate: byStage },
          { type: 'table', title: 'T', aggregate: byStage },
        ]}
      >
        {(w, i) => <span data-i={i}>{w.title}</span>}
      </DashboardGrid>,
    )
    expect(html).toContain('ant-col-lg-24')
    expect(html).toContain('ant-col-xs-24')
    expect(html).toContain('data-i="1"')
  })
  it('没有组件时提示', async () => {
    const html = await render(<DashboardGrid widgets={[]}>{() => null}</DashboardGrid>)
    expect(html).toContain('仪表盘没有配置任何组件')
  })
})
