import { describe, expect, it } from 'vitest'
import type { DashboardContext } from './dashboard.ts'
import { buildPivot, type PivotSpec, pivotCsv, pivotQueries, pivotValue, rowSpans } from './pivot.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    department: { type: 'string', format: 'uuid', title: '部门', 'x-zeokeel-type': 'department' },
    category: {
      type: 'string',
      title: '类别',
      oneOf: [
        { const: 'travel', title: '差旅' },
        { const: 'meal', title: '餐费' },
      ],
    },
    amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 },
    submitted_at: { type: 'string', format: 'date', title: '提交日期' },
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

const spec: PivotSpec = {
  rows: ['category'],
  columns: [{ field: 'submitted_at', trunc: 'month' }],
  metrics: [{ fn: 'sum', field: 'amount', as: 'amount' }],
  totals: { rows: true, columns: true },
}

describe('pivotQueries', () => {
  it('主查询按行 ∪ 列分组，合计各自另查一次', () => {
    const q = pivotQueries(spec, { field: 'status', op: 'eq', value: 'approved' })
    expect(q.main.groupBy).toEqual(['category', { field: 'submitted_at', trunc: 'month' }])
    expect(q.main.limit).toBe(1000)
    expect(q.main.filter).toEqual({ field: 'status', op: 'eq', value: 'approved' })
    expect(q.rowTotals?.groupBy).toEqual(['category'])
    expect(q.colTotals?.groupBy).toEqual([{ field: 'submitted_at', trunc: 'month' }])
    expect(q.grand?.groupBy).toBeUndefined()
    expect(q.grand?.metrics).toEqual(spec.metrics)
  })
  it('没有列分组时只有合计行（即总计），不查行合计', () => {
    const q = pivotQueries({ rows: ['category'], metrics: spec.metrics, totals: { rows: true, columns: true } })
    expect(q.rowTotals).toBeUndefined()
    expect(q.colTotals).toBeUndefined()
    expect(q.grand).toBeDefined()
  })
  it('不要合计时只有主查询', () => {
    const q = pivotQueries({ rows: ['category'], columns: ['department'], metrics: spec.metrics })
    expect(Object.keys(q)).toEqual(['main'])
  })
  it('只要行合计时不查总计', () => {
    const q = pivotQueries({ ...spec, totals: { rows: true } })
    expect(q.rowTotals).toBeDefined()
    expect(q.grand).toBeUndefined()
  })
})

describe('buildPivot', () => {
  const main = [
    { category: 'travel', submitted_at: '2026-11-01', amount: '100.00' },
    { category: 'meal', submitted_at: '2026-10-01', amount: '30.50' },
    { category: 'travel', submitted_at: '2026-10-01', amount: '200.00' },
    { category: null, submitted_at: '2026-11-01', amount: '5.00' },
  ]
  const results = {
    main,
    rowTotals: [
      { category: 'travel', amount: '300.00' },
      { category: 'meal', amount: '30.50' },
      { category: null, amount: '5.00' },
    ],
    colTotals: [
      { submitted_at: '2026-10-01', amount: '230.50' },
      { submitted_at: '2026-11-01', amount: '105.00' },
    ],
    grand: [{ amount: '335.50' }],
  }
  it('行、列按值排序（枚举按声明顺序，日期升序，空值在最后）', () => {
    const p = buildPivot(spec, results, ctx)
    expect(p.rows.map((r) => r.labels)).toEqual([['差旅'], ['餐费'], ['（空）']])
    expect(p.columns.map((c) => c.labels[0])).toEqual(['2026年10月', '2026年11月'])
  })
  it('单元格、行合计、列合计与总计', () => {
    const p = buildPivot(spec, results, ctx)
    const [travel, meal] = p.rows
    const [oct, nov] = p.columns
    expect(pivotValue(p, travel, oct, 'amount')).toBe('200.00')
    expect(pivotValue(p, meal, nov, 'amount')).toBeUndefined()
    expect(pivotValue(p, travel, undefined, 'amount')).toBe('300.00')
    expect(pivotValue(p, undefined, nov, 'amount')).toBe('105.00')
    expect(pivotValue(p, undefined, undefined, 'amount')).toBe('335.50')
    expect(p.hasRowTotals).toBe(true)
    expect(p.hasColumnTotals).toBe(true)
  })
  it('列数超过 maxColumns 时截断并记录截掉的列数', () => {
    const p = buildPivot({ ...spec, maxColumns: 1 }, results, ctx)
    expect(p.columns).toHaveLength(1)
    expect(p.truncated).toBe(1)
  })
  it('maxColumns 不超过 50', () => {
    const many = Array.from({ length: 60 }, (_, i) => ({
      category: 'travel',
      submitted_at: `2020-${String((i % 12) + 1).padStart(2, '0')}-01`.replace(
        '2020',
        String(2000 + Math.floor(i / 12)),
      ),
      amount: '1',
    }))
    const p = buildPivot({ ...spec, maxColumns: 99 }, { main: many }, ctx)
    expect(p.columns).toHaveLength(50)
    expect(p.truncated).toBe(10)
  })
  it('没有列分组时只有一列', () => {
    const s: PivotSpec = { rows: ['category'], metrics: spec.metrics, totals: { columns: true } }
    const p = buildPivot(s, { main: results.rowTotals, grand: results.grand }, ctx)
    expect(p.columns).toHaveLength(1)
    expect(pivotValue(p, p.rows[0], p.columns[0], 'amount')).toBe('300.00')
    expect(pivotValue(p, undefined, p.columns[0], 'amount')).toBe('335.50')
    expect(p.hasColumnTotals).toBe(true)
    expect(p.hasRowTotals).toBe(false)
  })
  it('人员、部门、关联分组显示名称', () => {
    const s: PivotSpec = { rows: ['department'], metrics: [{ fn: 'count', as: 'n' }] }
    const p = buildPivot(s, { main: [{ department: { id: 'd1', title: '财务部' }, n: 3 }] }, ctx)
    expect(p.rows[0]?.labels).toEqual(['财务部'])
  })
})

describe('rowSpans', () => {
  it('两级行头时第一级合并相同的连续单元格', () => {
    const s: PivotSpec = { rows: ['department', 'category'], metrics: [{ fn: 'count', as: 'n' }] }
    const p = buildPivot(
      s,
      {
        main: [
          { department: { id: 'a', title: '甲' }, category: 'travel', n: 1 },
          { department: { id: 'a', title: '甲' }, category: 'meal', n: 2 },
          { department: { id: 'b', title: '乙' }, category: 'meal', n: 3 },
        ],
      },
      ctx,
    )
    expect(rowSpans(p)).toEqual([2, 0, 1])
  })
})

describe('pivotCsv', () => {
  it('带 BOM，表头含行字段与列值，数值为原值，合计行列', () => {
    const p = buildPivot(
      spec,
      {
        main: [
          { category: 'travel', submitted_at: '2026-10-01', amount: '200.00' },
          { category: 'meal', submitted_at: '2026-11-01', amount: '30.50' },
        ],
        rowTotals: [
          { category: 'travel', amount: '200.00' },
          { category: 'meal', amount: '30.50' },
        ],
        colTotals: [
          { submitted_at: '2026-10-01', amount: '200.00' },
          { submitted_at: '2026-11-01', amount: '30.50' },
        ],
        grand: [{ amount: '230.50' }],
      },
      ctx,
    )
    const csv = pivotCsv(p, ctx, { total: '合计' })
    expect(csv.startsWith('﻿')).toBe(true)
    const lines = csv.slice(1).split('\r\n')
    expect(lines[0]).toBe('类别,2026年10月,2026年11月,合计')
    expect(lines[1]).toBe('差旅,200.00,,200.00')
    expect(lines[2]).toBe('餐费,,30.50,30.50')
    expect(lines[3]).toBe('合计,200.00,30.50,230.50')
  })
  it('含逗号、引号的文字加引号；以 = 开头的文字加单引号防公式', () => {
    const s: PivotSpec = { rows: ['category'], metrics: [{ fn: 'count', as: 'n' }] }
    const p = buildPivot(
      s,
      {
        main: [
          { category: 'a,"b"', n: 1 },
          { category: '=1+1', n: 2 },
        ],
      },
      ctx,
    )
    const lines = pivotCsv(p, ctx, { total: '合计' }).slice(1).split('\r\n')
    expect(lines).toContain('"a,""b""",1')
    expect(lines).toContain("'=1+1,2")
  })
  it('多个指标时列标题为 列值 · 指标', () => {
    const s: PivotSpec = {
      rows: ['category'],
      columns: ['submitted_at'],
      metrics: [
        { fn: 'sum', field: 'amount', as: 'amount' },
        { fn: 'count', as: 'n' },
      ],
    }
    const p = buildPivot(s, { main: [{ category: 'travel', submitted_at: '2026-10-05', amount: '1', n: 1 }] }, ctx)
    const head = pivotCsv(p, ctx, { total: '合计' }).slice(1).split('\r\n')[0]
    expect(head).toBe('类别,2026-10-05 · 金额（合计）,2026-10-05 · 数量')
  })
})
