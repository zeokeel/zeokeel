import { evaluateComputed } from '@zeokeel/cel'
import { describe, expect, it } from 'vitest'
import {
  type DashboardContext,
  dashboardLayouts,
  joinSources,
  multiCategoryData,
  multiTableData,
  sourceArgs,
  widgetObject,
} from './dashboard.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    department: { type: 'string', format: 'uuid', title: '部门', 'x-zeokeel-type': 'department' },
    amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 },
  },
}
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

describe('widgetObject 与 sourceArgs', () => {
  it('部件 object 缺省为视图对象', () => {
    expect(widgetObject({}, 'budget')).toBe('budget')
    expect(widgetObject({ object: 'expense' }, 'budget')).toBe('expense')
  })
  it('视图过滤只与视图对象的来源合并', () => {
    const vf = { field: 'year', op: 'eq', value: 2026 }
    const agg = { groupBy: ['department'], metrics: [{ fn: 'sum', field: 'amount', as: 'spent' }] }
    expect(sourceArgs({ object: 'budget', aggregate: agg }, 'budget', vf).filter).toEqual(vf)
    expect(sourceArgs({ object: 'expense', aggregate: agg }, 'budget', vf).filter).toBeUndefined()
  })
})

describe('joinSources', () => {
  const b = {
    alias: 'b',
    input: { groupBy: ['department'], metrics: [{ fn: 'sum' as const, field: 'amount', as: 'budget' }] },
    items: [
      { department: { id: 'd1', title: '研发部' }, budget: '1000.00' },
      { department: { id: 'd2', title: '销售部' }, budget: '0' },
    ],
    ctx,
  }
  const s = {
    alias: 's',
    input: { groupBy: ['department'], metrics: [{ fn: 'sum' as const, field: 'amount', as: 'spent' }] },
    items: [
      { department: 'd1', spent: '250.00' },
      { department: { id: 'd3', title: '行政部' }, spent: '80.00' },
    ],
    ctx,
  }
  const computed = [
    { as: 'rate', title: '执行率', expr: 'budget > 0.0 ? spent / budget : 0.0', format: 'percent' as const },
  ]
  it('按 join 字段合并各来源，缺的指标为空，计算列按 0 代入', () => {
    const j = joinSources([b, s], 'department', computed, evaluateComputed)
    expect(j.rows.map((r) => [r.key, r.values.budget, r.values.spent, r.values.rate])).toEqual([
      ['d1', '1000.00', '250.00', 0.25],
      ['d2', '0', undefined, 0],
      ['d3', undefined, '80.00', 0],
    ])
    expect(j.rows[0]?.label).toBe('研发部')
    expect(j.rows[2]?.label).toBe('行政部')
  })
  it('表达式出错时计算列为空', () => {
    const j = joinSources(
      [b, s],
      'department',
      [{ as: 'x', title: 'X', expr: 'nope +', format: 'number' }],
      evaluateComputed,
    )
    expect(j.rows[0]?.values.x).toBeNull()
  })
  it('表格：join 列 + 各来源指标 + 计算列，计算列按 format 显示', () => {
    const j = joinSources([b, s], 'department', computed, evaluateComputed)
    const t = multiTableData(j, [b, s], computed, 'department', ctx)
    expect(t.columns.map((c) => c.title)).toEqual(['部门', '金额（合计）', '金额（合计）', '执行率'])
    expect(t.rows[0]?.rate).toBe('25%')
    expect(t.rows[0]?.department).toBe('研发部')
    expect(t.rows[1]?.spent).toBe('—')
  })
  it('图表：类目为 join 值，系列为指标与计算列', () => {
    const j = joinSources([b, s], 'department', computed, evaluateComputed)
    const d = multiCategoryData(j, [b, s], computed, ctx)
    expect(d.categories).toEqual(['研发部', '销售部', '行政部'])
    expect(d.series.map((x) => x.name)).toEqual(['金额（合计）', '金额（合计）', '执行率'])
    expect(d.series[2]?.values).toEqual([0.25, 0, 0])
  })
})

describe('dashboardLayouts', () => {
  it('交叉表部件占整行', () => {
    expect(dashboardLayouts(['metric', 'pivot', 'bar'])[1]).toEqual({ xs: 24 })
  })
})
