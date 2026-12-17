// 带值（x-zeokeel-lookup，ADR-064）：选择关联记录后预填目标字段，不覆盖用户改过的值。
import { describe, expect, it } from 'vitest'
import { COMPOSITION } from './composition.ts'
import { applyLookups, lookupNeeds } from './lookup.ts'
import type { ObjectSchema } from './schema.ts'

const items: ObjectSchema = {
  type: 'object',
  properties: {
    product: { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'product' } },
    unit_price: { type: 'string', 'x-zeokeel-lookup': { ref: 'product', field: 'list_price' } },
    discount: { type: 'number', 'x-zeokeel-lookup': { ref: 'parent', field: 'default_discount' } },
  },
}
const schema: ObjectSchema = {
  type: 'object',
  properties: {
    customer: { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'customer' } },
    contact: { type: 'string', 'x-zeokeel-lookup': { ref: 'customer', field: 'contact_name' } },
    default_discount: { type: 'number' },
    lines: { type: 'array', items: items as never, [COMPOSITION]: { name: 'lines' } },
  },
}

describe('lookupNeeds：哪些关联记录需要读取', () => {
  it('表头 ref 改变时读取目标记录', () => {
    expect(lookupNeeds(schema, { customer: 'c1' }, { customer: 'c2' })).toEqual([
      { object: 'customer', id: 'c2', fills: [{ path: ['contact'], field: 'contact_name' }] },
    ])
    expect(lookupNeeds(schema, { customer: 'c1' }, { customer: 'c1' })).toEqual([])
    expect(lookupNeeds(schema, { customer: 'c1' }, { customer: undefined })).toEqual([])
  })

  it('明细行的 ref 改变（按 id / _key 对应行）时读取；同一记录只读一次', () => {
    const prev = { lines: [{ _key: 'a', product: 'p1' }, { _key: 'b' }] }
    const next = {
      lines: [
        { _key: 'b', product: 'p2' },
        { _key: 'a', product: 'p1' },
        { _key: 'c', product: 'p2' },
      ],
    }
    expect(lookupNeeds(schema, prev, next)).toEqual([
      {
        object: 'product',
        id: 'p2',
        fills: [
          { path: ['lines', 0, 'unit_price'], field: 'list_price', row: 'b' },
          { path: ['lines', 2, 'unit_price'], field: 'list_price', row: 'c' },
        ],
      },
      // 新行 c 另从单据带出折扣
      {
        object: '',
        id: '',
        parent: true,
        fills: [{ path: ['lines', 2, 'discount'], field: 'default_discount', row: 'c' }],
      },
    ])
  })
})

describe('applyLookups：写入未被用户改过的字段', () => {
  it('空值、上次带出的值、原记录的值可以覆盖；用户输入的值不覆盖', () => {
    const fills = [
      { path: ['contact'], field: 'contact_name' },
      { path: ['lines', 0, 'unit_price'], field: 'list_price' },
      { path: ['lines', 1, 'unit_price'], field: 'list_price' },
    ] as const
    const data = {
      contact: '',
      lines: [
        { _key: 'a', unit_price: '9.00' },
        { _key: 'b', unit_price: '7.00' },
      ],
    }
    const auto = new Map<string, unknown>([['lines.a.unit_price', '9.00']])
    const out = applyLookups(data, [...fills], { contact_name: '张三', list_price: '12.00' }, auto)
    expect(out.contact).toBe('张三')
    expect((out.lines as Array<Record<string, unknown>>).map((r) => r.unit_price)).toEqual(['12.00', '7.00'])
    expect(auto.get('lines.a.unit_price')).toBe('12.00')
    expect(auto.get('contact')).toBe('张三')
    expect(data.contact).toBe('')
  })

  it('按行键写入：读取期间行被移动或删除', () => {
    const data = { lines: [{ _key: 'x' }, { _key: 'a' }] }
    const out = applyLookups(
      data,
      [
        { path: ['lines', 0, 'unit_price'], field: 'list_price', row: 'a' },
        { path: ['lines', 1, 'unit_price'], field: 'list_price', row: 'gone' },
      ],
      { list_price: '5.00' },
      new Map(),
    )
    expect(out.lines).toEqual([{ _key: 'x' }, { _key: 'a', unit_price: '5.00' }])
  })

  it('目标值为空时不写入', () => {
    const out = applyLookups({ contact: '' }, [{ path: ['contact'], field: 'contact_name' }], {}, new Map())
    expect(out.contact).toBe('')
  })
})

describe('新增明细行从单据带值（ref: parent）', () => {
  it('新行（prev 中没有的行键）的 parent 带值直接取表单中的单据字段', () => {
    const prev = { default_discount: 0.1, lines: [] }
    const next = { default_discount: 0.1, lines: [{ _key: 'a' }] }
    const needs = lookupNeeds(schema, prev, next)
    expect(needs).toEqual([
      {
        object: '',
        id: '',
        parent: true,
        fills: [{ path: ['lines', 0, 'discount'], field: 'default_discount', row: 'a' }],
      },
    ])
  })
})
