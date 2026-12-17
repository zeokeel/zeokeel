import { describe, expect, it } from 'vitest'
import { detailFields, fieldsOf, inferLogicalType, listColumns, type ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  title: '商机',
  required: ['name'],
  properties: {
    name: { type: 'string', title: '名称', 'x-zeokeel-id': 'fld_name' },
    stage: {
      type: 'string',
      title: '阶段',
      oneOf: [
        { const: 'quoting', title: '报价' },
        { const: 'won', title: '赢单' },
      ],
    },
    total: { type: 'string', title: '金额', 'x-zeokeel-type': 'money' },
    secret: { type: 'string', title: '内部备注', 'x-zeokeel-access': 'none' },
    closed_on: { type: 'string', format: 'date', title: '结束日期' },
    customer: { type: 'string', format: 'uuid', title: '客户', 'x-zeokeel-ref': { object: 'customer' } },
    tags: { type: 'array', title: '标签', 'x-zeokeel-type': 'multienum', items: { type: 'string', enum: ['a', 'b'] } },
    rate: { type: 'number', title: '折扣率', 'x-zeokeel-type': 'percent', 'x-zeokeel-access': 'write' },
    hot: { type: 'boolean', title: '重点' },
    note: { type: 'string', title: '说明', 'x-zeokeel-type': 'longtext', 'x-zeokeel-access': 'read' },
    code: { type: 'string', title: '编号', readOnly: true, 'x-zeokeel-type': 'autonumber' },
  },
}

describe('inferLogicalType（第 5.5.4 节推断规则）', () => {
  it.each([
    [{ type: 'string' }, 'text'],
    [{ type: 'string', format: 'date' }, 'date'],
    [{ type: 'string', format: 'date-time' }, 'datetime'],
    [{ type: 'string', format: 'time' }, 'time'],
    [{ type: 'string', format: 'email' }, 'email'],
    [{ type: 'string', format: 'uri' }, 'url'],
    [{ type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'x' } }, 'ref'],
    [{ type: 'string', oneOf: [{ const: 'a' }] }, 'enum'],
    [{ type: 'string', enum: ['a'] }, 'enum'],
    [{ type: 'integer' }, 'integer'],
    [{ type: 'number' }, 'decimal'],
    [{ type: 'boolean' }, 'boolean'],
    [{ type: 'object' }, 'json'],
    [{ type: 'string', 'x-zeokeel-type': 'money' }, 'money'],
    [{ type: 'string', format: 'uuid', 'x-zeokeel-type': 'user' }, 'user'],
  ] as const)('%j → %s', (prop, want) => {
    expect(inferLogicalType(prop)).toBe(want)
  })

  it('无法推断时返回 undefined', () => {
    expect(inferLogicalType({ type: 'string', format: 'uuid' })).toBeUndefined()
    expect(inferLogicalType({ type: 'array' })).toBeUndefined()
  })
})

describe('fieldsOf', () => {
  it('按声明顺序列出字段，排除 x-zeokeel-access: none', () => {
    const names = fieldsOf(schema).map((f) => f.name)
    expect(names).toEqual(['name', 'stage', 'total', 'closed_on', 'customer', 'tags', 'rate', 'hot', 'note', 'code'])
  })

  it('字段元数据', () => {
    const f = fieldsOf(schema)
    const stage = f.find((x) => x.name === 'stage')
    expect(stage).toMatchObject({
      title: '阶段',
      type: 'enum',
      access: 'read',
      options: [
        { value: 'quoting', title: '报价' },
        { value: 'won', title: '赢单' },
      ],
    })
    expect(f.find((x) => x.name === 'name')).toMatchObject({ id: 'fld_name', required: true, type: 'text' })
    expect(f.find((x) => x.name === 'rate')?.access).toBe('write')
    expect(f.find((x) => x.name === 'code')?.readOnly).toBe(true)
    expect(f.find((x) => x.name === 'customer')?.ref).toEqual({ object: 'customer' })
    expect(f.find((x) => x.name === 'tags')?.options).toEqual([
      { value: 'a', title: 'a' },
      { value: 'b', title: 'b' },
    ])
  })

  it('缺少 title 时用字段名', () => {
    const f = fieldsOf({ type: 'object', properties: { x: { type: 'string' } } })
    expect(f[0]?.title).toBe('x')
  })

  it('没有 properties 时为空', () => {
    expect(fieldsOf({ type: 'object' })).toEqual([])
  })
})

describe('自动生成的视图（第 5.11 节）', () => {
  it('列表取前 8 个可读字段', () => {
    expect(listColumns(schema).map((c) => c.name)).toEqual([
      'name',
      'stage',
      'total',
      'closed_on',
      'customer',
      'tags',
      'rate',
      'hot',
    ])
  })

  it('列表列数可指定', () => {
    expect(listColumns(schema, 2).map((c) => c.name)).toEqual(['name', 'stage'])
  })

  it('详情显示全部可读字段', () => {
    expect(detailFields(schema)).toHaveLength(10)
  })
})
