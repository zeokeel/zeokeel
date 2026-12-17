import { describe, expect, it } from 'vitest'
import {
  aggregateCardInput,
  cardFieldValues,
  chartInputOf,
  chartTsv,
  listCardHref,
  listCardQueryArgs,
  modelChartTable,
  recordCardSpec,
  recordCardTitle,
} from './assistantCards.ts'
import type { FormatOptions } from './format.ts'
import type { UiManifest } from './manifest.ts'

// 对话卡片（ADR-275、276）的纯逻辑：关键字段、标题、列表查询参数、"在应用中查看全部" 地址、图表表格与复制数据。

const fmt: FormatOptions = { locale: 'zh-CN', timeZone: 'Asia/Shanghai', yes: '是', no: '否' }

const manifest: UiManifest = {
  objects: {
    customer: {
      title: '客户',
      titleField: 'name',
      stateMachine: { field: 'status', transitions: [] },
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '名称' },
          status: {
            type: 'string',
            title: '状态',
            oneOf: [
              { const: 'active', title: '合作中' },
              { const: 'lost', title: '已流失' },
            ],
          },
          level: {
            type: 'string',
            title: '等级',
            oneOf: [
              { const: 'a', title: '重要' },
              { const: 'b', title: '普通' },
            ],
          },
          owner: { type: 'string', format: 'uuid', title: '负责人', 'x-zeokeel-type': 'user' },
          industry_ref: { type: 'string', format: 'uuid', title: '行业', 'x-zeokeel-ref': { object: 'industry' } },
          amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', 'x-zeokeel-currency': 'CNY' },
          note: { type: 'string', title: '备注' },
          phone: { type: 'string', title: '电话' },
          secret: { type: 'string', title: '密级', 'x-zeokeel-access': 'none' },
        },
      },
    },
    memo: { title: '便签', schema: { type: 'object', properties: { body: { type: 'string', title: '内容' } } } },
  },
}

describe('记录卡片', () => {
  it('标题字段、状态字段、关键字段（列表列中除标题与状态外前 5 个可读字段）', () => {
    const spec = recordCardSpec(manifest, 'customer')
    expect(spec?.titleField).toBe('name')
    expect(spec?.state?.name).toBe('status')
    expect(spec?.fields.map((f) => f.name)).toEqual(['level', 'owner', 'industry_ref', 'amount', 'note'])
    expect(recordCardSpec(manifest, 'customer', 2)?.fields.map((f) => f.name)).toEqual(['level', 'owner'])
    expect(spec?.expand).toEqual(['industry_ref'])
    expect(recordCardSpec(manifest, 'nope')).toBeUndefined()
  })

  it('没有 titleField 时用第一个文本列', () => {
    const spec = recordCardSpec(manifest, 'memo')
    expect(spec?.titleField).toBe('body')
    expect(spec?.fields).toEqual([])
  })

  it('字段值业务化；空值与未解析成名称的人员 / 关联（仍是 ID）不显示', () => {
    const spec = recordCardSpec(manifest, 'customer')
    if (!spec) throw new Error('spec')
    const row = {
      id: '0193c1d2-0000-7000-8000-000000000001',
      name: '华东建设',
      status: 'active',
      level: 'a',
      owner: '0193c1d2-0000-7000-8000-00000000abcd',
      industry_ref: { id: 'x', title: '建筑' },
      amount: '1200.5',
      note: '',
    }
    expect(recordCardTitle(row, spec, fmt)).toBe('华东建设')
    expect(cardFieldValues(row, spec, fmt)).toEqual([
      { name: 'level', title: '等级', text: '重要' },
      { name: 'industry_ref', title: '行业', text: '建筑' },
      { name: 'amount', title: '金额', text: '¥1,200.50' },
    ])
    expect(recordCardTitle({ id: 'r1' }, spec, fmt)).toBe('')
  })
})

describe('列表卡片', () => {
  it('按 id in [...] 重新查询前 5 条，只取需要的字段', () => {
    const spec = recordCardSpec(manifest, 'customer', 2)
    if (!spec) throw new Error('spec')
    expect(listCardQueryArgs(spec, ['r1', 'r2'])).toEqual({
      fields: ['id', 'name', 'status', 'level', 'owner'],
      limit: 5,
      filter: { field: 'id', op: 'in', value: ['r1', 'r2'] },
    })
  })

  it('"在应用中查看全部" 带筛选条件（JSON 编码）', () => {
    expect(listCardHref('crm', 'customer')).toBe('/a/crm/objects/customer')
    expect(listCardHref('crm', 'customer', { field: 'level', op: 'eq', value: 'a' })).toBe(
      `/a/crm/objects/customer?filter=${encodeURIComponent('{"field":"level","op":"eq","value":"a"}')}`,
    )
  })
})

describe('图表卡片', () => {
  it('aggregate 卡片转为 AggregateInput', () => {
    expect(aggregateCardInput({ groupBy: ['region'], metrics: [{ fn: 'sum', field: 'amount', as: 'total' }] })).toEqual(
      { groupBy: ['region'], metrics: [{ fn: 'sum', field: 'amount', as: 'total' }] },
    )
  })

  it('柱状 / 折线只画第一个指标（量纲不同的指标同轴会看不清），表格仍列出全部指标', () => {
    const input = aggregateCardInput({
      groupBy: ['stage'],
      metrics: [
        { fn: 'sum', field: 'amount', as: 'total' },
        { fn: 'count', as: 'n' },
      ],
    })
    expect(chartInputOf(input).metrics).toEqual([{ fn: 'sum', field: 'amount', as: 'total' }])
    expect(input.metrics).toHaveLength(2)
  })

  it('present_chart 数据的表格版本与复制数据（制表符分隔）', () => {
    const table = modelChartTable(
      {
        categories: ['华东', '华北'],
        series: [
          { name: '销售额', values: [1200.5, null] },
          { name: '毛利', values: [300, 100] },
        ],
      },
      { label: '类目', locale: 'zh-CN', unit: '元' },
    )
    expect(table.columns).toEqual([
      { key: 'c', title: '类目', numeric: false },
      { key: 's0', title: '销售额（元）', numeric: true },
      { key: 's1', title: '毛利（元）', numeric: true },
    ])
    expect(table.rows[0]).toEqual({ key: '0', c: '华东', s0: '1,200.5', s1: '300' })
    expect(table.rows[1]?.s0).toBe('—')
    expect(chartTsv(table.columns, table.rows)).toBe('类目\t销售额（元）\t毛利（元）\n华东\t1,200.5\t300\n华北\t—\t100')
  })
})
