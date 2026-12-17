import { describe, expect, it } from 'vitest'
import {
  categoryData,
  type DashboardContext,
  dashboardLayout,
  dashboardLayouts,
  filterSummary,
  formatComputed,
  formatMetric,
  groupSpecs,
  kpiText,
  metricTitle,
  metricValue,
  slices,
  tableData,
  truncLabel,
  widgetArgs,
} from './dashboard.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'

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
    customer_id: {
      type: 'string',
      format: 'uuid',
      title: '客户',
      'x-zeokeel-type': 'ref',
      'x-zeokeel-ref': { object: 'customer' },
    },
    is_key: { type: 'boolean', title: '重点' },
    created_at: { type: 'string', format: 'date-time', title: '创建时间' },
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

describe('widgetArgs', () => {
  it('原样使用 widget 的 aggregate 参数', () => {
    const a = { groupBy: ['stage'], metrics: [{ fn: 'count', as: 'n' }] }
    expect(widgetArgs(a)).toEqual(a)
  })
  it('视图的默认过滤与 widget 的过滤用 and 合并', () => {
    const view = { field: 'stage', op: 'ne', value: 'lost' }
    const own = { field: 'is_key', op: 'eq', value: true }
    expect(widgetArgs({ metrics: [{ fn: 'count', as: 'n' }], filter: own }, view).filter).toEqual({ and: [view, own] })
    expect(widgetArgs({ metrics: [{ fn: 'count', as: 'n' }] }, view).filter).toEqual(view)
  })
  it('缺少 metrics 时报错', () => {
    expect(() => widgetArgs({ groupBy: ['stage'] })).toThrow(/metrics/)
    expect(() => widgetArgs(null)).toThrow(/metrics/)
  })
})

describe('groupSpecs', () => {
  it('字符串与对象形式统一为 {field, trunc?}', () => {
    expect(groupSpecs({ metrics: [], groupBy: ['stage', { field: 'created_at', trunc: 'month' }] })).toEqual([
      { field: 'stage' },
      { field: 'created_at', trunc: 'month' },
    ])
    expect(groupSpecs({ metrics: [] })).toEqual([])
  })
})

describe('truncLabel', () => {
  it('按截断单位显示日期，不受时区影响', () => {
    expect(truncLabel('2026-03-01', 'month', 'zh-CN')).toBe('2026年3月')
    expect(truncLabel('2026-04-01', 'quarter', 'zh-CN')).toBe('2026 Q2')
    expect(truncLabel('2026-01-01', 'year', 'zh-CN')).toBe('2026')
    expect(truncLabel('2026-03-09', 'day', 'zh-CN')).toBe('2026/03/09')
    expect(truncLabel('2026-03-09', 'week', 'zh-CN')).toBe('2026/03/09')
  })
  it('无法解析时原样返回', () => {
    expect(truncLabel('x', 'month', 'zh-CN')).toBe('x')
  })
})

describe('metricTitle', () => {
  it('无字段的 count 显示 "数量"，其余为 字段（函数）', () => {
    expect(metricTitle({ fn: 'count', as: 'n' }, ctx)).toBe('数量')
    expect(metricTitle({ fn: 'sum', field: 'total', as: 'amount' }, ctx)).toBe('金额（合计）')
    expect(metricTitle({ fn: 'count_distinct', field: 'customer_id', as: 'c' }, ctx)).toBe('客户（去重计数）')
  })
  it('字段不可读或不存在时使用别名', () => {
    expect(metricTitle({ fn: 'sum', field: 'secret', as: 'x' }, ctx)).toBe('x（合计）')
  })
})

describe('formatMetric', () => {
  it('money / decimal 字段的 sum 按字段精度格式化（金额带币种）', () => {
    expect(formatMetric({ fn: 'sum', field: 'total', as: 'a' }, '1234.5', ctx)).toBe('¥1,234.50')
  })
  it('KPI 空值语义：没有数据为 —，计算结果为 0 显示 0', () => {
    expect(formatMetric({ fn: 'sum', field: 'total', as: 'a' }, null, ctx)).toBe('—')
    expect(formatMetric({ fn: 'sum', field: 'total', as: 'a' }, '0', ctx)).toBe('¥0.00')
    expect(formatMetric({ fn: 'count', as: 'n' }, 0, ctx)).toBe('0')
  })
  it('count 按整数格式化；空值显示 —', () => {
    expect(formatMetric({ fn: 'count', as: 'n' }, 12345, ctx)).toBe('12,345')
    expect(formatMetric({ fn: 'count', as: 'n' }, null, ctx)).toBe('—')
  })
  it('avg 至多两位小数', () => {
    expect(formatMetric({ fn: 'avg', field: 'is_key', as: 'a' }, 1.23456, ctx)).toBe('1.23')
  })
})

describe('metricValue', () => {
  it('取第一行的第一个指标', () => {
    expect(metricValue({ metrics: [{ fn: 'count', as: 'n' }] }, [{ n: 7 }])).toBe(7)
    expect(metricValue({ metrics: [{ fn: 'count', as: 'n' }] }, [])).toBeNull()
  })
})

describe('categoryData', () => {
  it('一个分组：类目 = 分组值（enum 显示标题、空值显示"（空）"），每个指标一个系列', () => {
    const d = categoryData(
      {
        groupBy: ['stage'],
        metrics: [
          { fn: 'count', as: 'n' },
          { fn: 'sum', field: 'total', as: 'amount' },
        ],
      },
      [
        { stage: 'lead', n: 3, amount: '10.50' },
        { stage: 'won', n: 5, amount: '20' },
        { stage: null, n: 1, amount: null },
      ],
      ctx,
    )
    expect(d.categories).toEqual(['线索', '赢单', '（空）'])
    expect(d.series).toEqual([
      { name: '数量', values: [3, 5, 1] },
      { name: '金额（合计）', values: [10.5, 20, null] },
    ])
  })
  it('两个分组：第二个分组的值作为系列，只取第一个指标', () => {
    const d = categoryData(
      { groupBy: [{ field: 'created_at', trunc: 'month' }, 'is_key'], metrics: [{ fn: 'count', as: 'n' }] },
      [
        { created_at: '2026-01-01', is_key: true, n: 1 },
        { created_at: '2026-01-01', is_key: false, n: 2 },
        { created_at: '2026-02-01', is_key: false, n: 4 },
      ],
      ctx,
    )
    expect(d.categories).toEqual(['2026年1月', '2026年2月'])
    expect(d.series).toEqual([
      { name: '是', values: [1, null] },
      { name: '否', values: [2, 4] },
    ])
  })
  it('ref 分组显示目标记录标题；无标题时显示 ID', () => {
    const d = categoryData(
      { groupBy: ['customer_id'], metrics: [{ fn: 'count', as: 'n' }] },
      [
        { customer_id: { id: 'c1', title: '甲公司' }, n: 1 },
        { customer_id: { id: 'c2', title: null }, n: 2 },
      ],
      ctx,
    )
    expect(d.categories).toEqual(['甲公司', 'c2'])
  })
  it('系列超过 8 个时，可加总的指标把其余合并为"其他"', () => {
    const items = Array.from({ length: 10 }, (_, i) => ({ stage: 'lead', created_at: `2026-01-${10 + i}`, n: 1 }))
    const d = categoryData(
      { groupBy: ['stage', { field: 'created_at', trunc: 'day' }], metrics: [{ fn: 'count', as: 'n' }] },
      items,
      ctx,
    )
    expect(d.series).toHaveLength(8)
    expect(d.series[7]).toEqual({ name: '其他', values: [3] })
  })
  it('不可加总的指标（avg 等）超过 8 个系列时截断', () => {
    const items = Array.from({ length: 10 }, (_, i) => ({ stage: 'lead', created_at: `2026-01-${10 + i}`, a: 1 }))
    const d = categoryData(
      { groupBy: ['stage', { field: 'created_at', trunc: 'day' }], metrics: [{ fn: 'avg', field: 'total', as: 'a' }] },
      items,
      ctx,
    )
    expect(d.series).toHaveLength(8)
    expect(d.series.map((s) => s.name)).not.toContain('其他')
  })
})

describe('slices', () => {
  it('第一个分组为扇区名，第一个指标为值；空值的行跳过', () => {
    expect(
      slices(
        { groupBy: ['stage'], metrics: [{ fn: 'sum', field: 'total', as: 'a' }] },
        [
          { stage: 'lead', a: '1.5' },
          { stage: 'won', a: null },
        ],
        ctx,
      ),
    ).toEqual([{ name: '线索', value: 1.5 }])
  })
  it('超过 8 个扇区时把最小的合并为"其他"', () => {
    const items = Array.from({ length: 10 }, (_, i) => ({ created_at: `2026-01-${10 + i}`, n: i + 1 }))
    const s = slices(
      { groupBy: [{ field: 'created_at', trunc: 'day' }], metrics: [{ fn: 'count', as: 'n' }] },
      items,
      ctx,
    )
    expect(s).toHaveLength(8)
    expect(s[0]?.value).toBe(10)
    expect(s[7]).toEqual({ name: '其他', value: 1 + 2 + 3 })
  })
})

describe('tableData', () => {
  it('列 = 分组字段 + 指标；单元格为格式化文本', () => {
    const t = tableData(
      { groupBy: ['stage'], metrics: [{ fn: 'sum', field: 'total', as: 'a' }] },
      [{ stage: 'won', a: '3' }],
      ctx,
    )
    expect(t.columns).toEqual([
      { key: 'stage', title: '阶段', numeric: false },
      { key: 'a', title: '金额（合计）', numeric: true },
    ])
    expect(t.rows).toEqual([{ key: '0', stage: '赢单', a: '¥3.00' }])
  })
})

describe('dashboardLayout', () => {
  it('指标卡占 1/4 宽，图表 1/2，表格整行；小屏都占整行', () => {
    expect(dashboardLayout('metric')).toEqual({ xs: 24, sm: 12, lg: 6 })
    expect(dashboardLayout('bar')).toEqual({ xs: 24, lg: 12 })
    expect(dashboardLayout('pie')).toEqual({ xs: 24, lg: 12 })
    expect(dashboardLayout('table')).toEqual({ xs: 24 })
  })
})

describe('dashboardLayouts（整行铺满，右侧不留空）', () => {
  const lg = (types: Parameters<typeof dashboardLayouts>[0]) => dashboardLayouts(types).map((l) => l.lg ?? l.xs)
  it('资产模板：3 个指标卡各占 1/3，两个图表并排，表格整行，最后单个图表整行', () => {
    expect(lg(['metric', 'metric', 'metric', 'bar', 'pie', 'table', 'line'])).toEqual([8, 8, 8, 12, 12, 24, 24])
  })
  it('指标卡每行至多 4 个；余下的平分一行', () => {
    expect(lg(['metric', 'metric', 'metric', 'metric', 'metric', 'metric'])).toEqual([6, 6, 6, 6, 12, 12])
    expect(lg(['metric'])).toEqual([24])
  })
  it('连续图表两两并排；被表格隔开后重新计数', () => {
    expect(lg(['bar', 'table', 'pie', 'line', 'bar'])).toEqual([24, 24, 12, 12, 24])
  })
  it('小屏一律整行', () => {
    for (const l of dashboardLayouts(['metric', 'bar', 'table'])) expect(l.xs).toBe(24)
  })
})

describe('filterSummary（视图过滤条件的文字说明，统计口径透明）', () => {
  const sch: ObjectSchema = {
    type: 'object',
    properties: {
      status: {
        type: 'string',
        title: '状态',
        oneOf: [
          { const: 'idle', title: '闲置' },
          { const: 'scrapped', title: '已报废' },
        ],
      },
      amount: { type: 'integer', title: '数量' },
    },
  }
  const fields = new Map(fieldsOf(sch).map((f) => [f.name, f]))
  const op = (o: string) => ({ eq: '等于', ne: '不等于', in: '属于', is_null: '为空', gt: '大于' })[o] ?? o
  const sum = (f: unknown) => filterSummary(f, { fields, fmt: ctx.fmt, op, and: '且', or: '或', not: '不满足' })
  it('单个条件：字段名 + 操作 + 值的显示名', () => {
    expect(sum({ field: 'status', op: 'ne', value: 'scrapped' })).toBe('状态 不等于 已报废')
  })
  it('数组值用顿号连接；is_null 不带值', () => {
    expect(sum({ field: 'status', op: 'in', value: ['idle', 'scrapped'] })).toBe('状态 属于 闲置、已报废')
    expect(sum({ field: 'amount', op: 'is_null' })).toBe('数量 为空')
  })
  it('and / or / not 组合', () => {
    expect(
      sum({
        and: [
          { field: 'status', op: 'eq', value: 'idle' },
          { field: 'amount', op: 'gt', value: 3 },
        ],
      }),
    ).toBe('状态 等于 闲置 且 数量 大于 3')
    expect(
      sum({
        or: [
          { field: 'status', op: 'eq', value: 'idle' },
          { field: 'amount', op: 'gt', value: 3 },
        ],
      }),
    ).toBe('状态 等于 闲置 或 数量 大于 3')
    expect(sum({ not: { field: 'status', op: 'eq', value: 'idle' } })).toBe('不满足（状态 等于 闲置）')
  })
  it('没有过滤时为 undefined；未知字段显示字段名', () => {
    expect(sum(undefined)).toBeUndefined()
    expect(sum({ field: 'x', op: 'eq', value: 1 })).toBe('x 等于 1')
  })
})

describe('formatComputed（计算列）', () => {
  it('money 格式带币种；无法计算为 —', () => {
    const c = { as: 'r', title: 'r', expr: 'a', format: 'money' as const }
    expect(formatComputed(c, 1234.5, ctx)).toBe('¥1,234.50')
    expect(formatComputed(c, 0, ctx)).toBe('¥0.00')
    expect(formatComputed(c, null, ctx)).toBe('—')
  })
})

describe('kpiText（指标卡的空值语义，ADR-128）', () => {
  it('计数与合计没有匹配记录时是计算结果 0，显示 0', () => {
    expect(kpiText({ fn: 'count', as: 'n' }, null, ctx)).toBe('0')
    expect(kpiText({ fn: 'sum', field: 'total', as: 'a' }, null, ctx)).toBe('¥0.00')
  })
  it('平均、最小、最大没有数据时显示 —（无法计算）', () => {
    expect(kpiText({ fn: 'avg', field: 'total', as: 'a' }, null, ctx)).toBe('—')
    expect(kpiText({ fn: 'max', field: 'total', as: 'a' }, undefined, ctx)).toBe('—')
  })
  it('有值时同 formatMetric', () => {
    expect(kpiText({ fn: 'sum', field: 'total', as: 'a' }, '12', ctx)).toBe('¥12.00')
  })
})
