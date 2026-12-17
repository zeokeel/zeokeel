import { describe, expect, it } from 'vitest'
import type { DashboardContext } from './dashboard.ts'
import { GanttChart } from './GanttView.tsx'
import { ganttLayout } from './gantt.ts'
import { PivotGrid } from './PivotView.tsx'
import { buildPivot } from './pivot.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'
import { render } from './testing.tsx'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    start_date: { type: 'string', format: 'date', title: '开始' },
    due_date: { type: 'string', format: 'date', title: '结束' },
    progress: { type: 'number', title: '进度', 'x-zeokeel-type': 'percent' },
    preds: { type: 'array', title: '前置', items: { type: 'string', format: 'uuid' }, 'x-zeokeel-type': 'multiref' },
    category: {
      type: 'string',
      title: '类别',
      oneOf: [
        { const: 'travel', title: '差旅' },
        { const: 'meal', title: '餐费' },
      ],
    },
    amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 },
  },
}

const tasks = ganttLayout(
  [
    { id: 'a', name: '需求调研', start_date: '2026-12-07', due_date: '2026-12-09', progress: 0.5 },
    { id: 'b', name: '方案设计', start_date: '2026-12-10', due_date: '2026-12-14', preds: ['a'] },
  ],
  {
    startField: 'start_date',
    endField: 'due_date',
    titleField: 'name',
    progressField: 'progress',
    dependsOnField: 'preds',
  },
  schema,
  'Asia/Shanghai',
)

describe('GanttChart', () => {
  it('左侧列出任务，右侧条形带可访问名称、进度与依赖线，今天线在时间窗内显示', async () => {
    const html = await render(
      <GanttChart tasks={tasks} scale="day" anchor="2026-12-10" today="2026-12-10" editable titleHeader="名称" />,
    )
    expect(html).toContain('data-task-row="a"')
    expect(html).toContain('aria-label="需求调研，12/7 至 12/9，完成 50%"')
    expect(html).toContain('data-progress="0.5"')
    expect(html).toContain('data-dependency="a&gt;b"')
    expect(html).toContain('data-today-line')
    expect(html).toContain('data-bar-end')
  })
  it('没有修改权限时不能拖动（没有改结束日期的把手）', async () => {
    const html = await render(
      <GanttChart
        tasks={tasks}
        scale="week"
        anchor="2026-12-10"
        today="2030-01-01"
        editable={false}
        titleHeader="名称"
      />,
    )
    expect(html).not.toContain('data-bar-end')
    expect(html).not.toContain('data-today-line')
    expect(html).toContain('data-scale="week"')
  })
})

const ctx: DashboardContext = {
  fields: new Map(fieldsOf(schema).map((f) => [f.name, f])),
  fmt: { locale: 'zh-CN', timeZone: 'Asia/Shanghai', yes: '是', no: '否' },
  labels: {
    empty: '（空）',
    other: '其他',
    count: '数量',
    fn: { count: '计数', count_distinct: '去重计数', sum: '合计', avg: '平均', min: '最小', max: '最大' },
  },
}

describe('PivotGrid', () => {
  it('行头、列头、格式化金额、合计行列', async () => {
    const p = buildPivot(
      {
        rows: ['category'],
        columns: [{ field: 'start_date', trunc: 'month' }],
        metrics: [{ fn: 'sum', field: 'amount', as: 'amount' }],
        totals: { rows: true, columns: true },
      },
      {
        main: [
          { category: 'travel', start_date: '2026-11-01', amount: '1200.00' },
          { category: 'meal', start_date: '2026-12-01', amount: '80.50' },
        ],
        rowTotals: [
          { category: 'travel', amount: '1200.00' },
          { category: 'meal', amount: '80.50' },
        ],
        colTotals: [
          { start_date: '2026-11-01', amount: '1200.00' },
          { start_date: '2026-12-01', amount: '80.50' },
        ],
        grand: [{ amount: '1280.50' }],
      },
      ctx,
    )
    const html = await render(<PivotGrid p={p} title="部门月度费用" ctx={ctx} />)
    expect(html).toContain('data-pivot')
    expect(html).toContain('<caption')
    expect(html).toContain('差旅')
    expect(html).toContain('2026年11月')
    expect(html).toContain('1,200.00')
    expect(html).toContain('1,280.50')
    expect(html).toContain('总计')
    expect(html).toContain('data-row="total"')
  })
})
