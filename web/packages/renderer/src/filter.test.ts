import { describe, expect, it } from 'vitest'
import { buildFilter, type FilterRow, opsFor, quickFilterNode } from './filter.ts'
import { type FieldMeta, fieldsOf, type ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称' },
    amount: { type: 'string', 'x-zeokeel-type': 'money' },
    stage: { type: 'string', oneOf: [{ const: 'a' }] },
    tags: { type: 'array', 'x-zeokeel-type': 'multienum' },
    owner: { type: 'string', format: 'uuid', 'x-zeokeel-type': 'user' },
    day: { type: 'string', format: 'date' },
  },
}
const byName = new Map(fieldsOf(schema).map((x) => [x.name, x]))
const get = (n: string): FieldMeta => {
  const x = byName.get(n)
  if (!x) throw new Error(n)
  return x
}
const f = {
  name: get('name'),
  amount: get('amount'),
  stage: get('stage'),
  tags: get('tags'),
  owner: get('owner'),
  day: get('day'),
}

describe('opsFor（第 7.2.1 节：按类型可用的操作符）', () => {
  it('文本', () => {
    expect(opsFor(f.name)).toEqual(['eq', 'ne', 'contains', 'starts_with', 'in', 'nin', 'is_null'])
  })
  it('金额', () => {
    expect(opsFor(f.amount)).toEqual(['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'between', 'in', 'nin', 'is_null'])
  })
  it('枚举、多选、人员、日期', () => {
    expect(opsFor(f.stage)).toEqual(['eq', 'ne', 'in', 'nin', 'is_null'])
    expect(opsFor(f.tags)).toEqual(['has_any', 'has_all', 'is_null'])
    expect(opsFor(f.owner)).toEqual(['eq', 'ne', 'in', 'nin', 'is_null'])
    expect(opsFor(f.day)).toEqual(['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'between', 'is_null'])
  })
})

describe('quickFilterNode（快捷筛选）', () => {
  it('文本用 contains，枚举用 eq，多选用 has_any；空值不产生条件', () => {
    expect(quickFilterNode(f.name, '华东')).toEqual({ field: 'name', op: 'contains', value: '华东' })
    expect(quickFilterNode(f.stage, 'a')).toEqual({ field: 'stage', op: 'eq', value: 'a' })
    expect(quickFilterNode(f.stage, ['a', 'b'])).toEqual({ field: 'stage', op: 'in', value: ['a', 'b'] })
    expect(quickFilterNode(f.tags, ['x'])).toEqual({ field: 'tags', op: 'has_any', value: ['x'] })
    expect(quickFilterNode(f.name, '')).toBeUndefined()
    expect(quickFilterNode(f.stage, [])).toBeUndefined()
  })

  it('金额的值为字符串（第 7.2.1 节）', () => {
    expect(quickFilterNode(f.amount, 100)).toEqual({ field: 'amount', op: 'eq', value: '100' })
  })
})

describe('buildFilter（视图默认过滤 AND 快捷筛选 AND 高级筛选）', () => {
  const rows: FilterRow[] = [
    { field: 'amount', op: 'gte', value: '100' },
    { field: 'name', op: 'is_null', value: true },
    { field: 'name', op: 'contains', value: '' },
  ]

  it('组合为 and；忽略不完整的行', () => {
    expect(
      buildFilter({
        base: { field: 'stage', op: 'nin', value: ['won'] },
        quick: { name: '甲' },
        advanced: rows,
        fields: [f.name, f.amount, f.stage],
      }),
    ).toEqual({
      and: [
        { field: 'stage', op: 'nin', value: ['won'] },
        { field: 'name', op: 'contains', value: '甲' },
        { field: 'amount', op: 'gte', value: '100' },
        { field: 'name', op: 'is_null', value: true },
      ],
    })
  })

  it('只有一个条件时不包 and；没有条件时为 undefined', () => {
    expect(buildFilter({ quick: { name: '甲' }, fields: [f.name] })).toEqual({
      field: 'name',
      op: 'contains',
      value: '甲',
    })
    expect(buildFilter({ fields: [] })).toBeUndefined()
  })
})
