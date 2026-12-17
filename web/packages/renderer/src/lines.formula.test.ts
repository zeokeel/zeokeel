// 明细行内公式、单据汇总预览与明细规则（第 12.3.3 节，ADR-060 / ADR-062）。
import { createCel } from '@zeokeel/cel'
import { describe, expect, it } from 'vitest'
import { COMPOSITION } from './composition.ts'
import { applyFormulas } from './formula.ts'
import type { ObjectSchema } from './schema.ts'
import { celErrors } from './validation.ts'

const cel = createCel({ timeZone: 'Asia/Shanghai' })
const user = { id: 'u1', roles: [], departments: [] }
const now = new Date('2026-12-10T00:00:00Z')
const ctx = { cel, user, now, timeZone: 'UTC' }

const items: ObjectSchema = {
  type: 'object',
  properties: {
    price: { type: 'string', 'x-zeokeel-type': 'money' },
    qty: { type: 'number' },
    subtotal: {
      type: 'string',
      readOnly: true,
      'x-zeokeel-type': 'money',
      'x-zeokeel-formula': 'self.price * self.qty',
    },
  },
  'x-zeokeel-validations': [
    { rule: 'self.qty > 0.0', message: '数量须大于 0', fieldPath: '.qty' },
    { rule: "ref.product.status == 'active'", message: '该产品已停售', serverOnly: true },
  ],
}
const schema: ObjectSchema = {
  type: 'object',
  properties: {
    total: {
      type: 'string',
      readOnly: true,
      'x-zeokeel-type': 'money',
      'x-zeokeel-rollup': { relation: 'lines', aggregate: 'sum', field: 'subtotal' },
    },
    count: { type: 'integer', readOnly: true, 'x-zeokeel-rollup': { relation: 'lines', aggregate: 'count' } },
    filtered: {
      type: 'string',
      readOnly: true,
      'x-zeokeel-type': 'money',
      'x-zeokeel-rollup': { relation: 'lines', aggregate: 'sum', field: 'subtotal', filter: 'self.qty > 1.0' },
    },
    lines: { type: 'array', items: items as never, [COMPOSITION]: { name: 'lines', totals: ['subtotal'] } },
  },
  'x-zeokeel-validations': [{ rule: 'children.lines.size() > 0', message: '至少一行', serverOnly: true }],
}

describe('applyFormulas：明细逐行求值，单据汇总实时预览', () => {
  it('行内公式', () => {
    const out = applyFormulas(
      schema,
      {
        lines: [
          { price: '2.5', qty: 2 },
          { price: '1', qty: 3 },
        ],
      },
      ctx,
    )
    expect((out.lines as Array<Record<string, unknown>>).map((r) => r.subtotal)).toEqual(['5.00', '3.00'])
  })

  it('sum / count 汇总按明细预览（金额按两位小数）；带筛选条件的汇总不预览', () => {
    const out = applyFormulas(
      schema,
      {
        lines: [
          { price: '2.5', qty: 2 },
          { price: '0.1', qty: 3 },
        ],
      },
      ctx,
    )
    expect(out.total).toBe('5.30')
    expect(out.count).toBe(2)
    expect(out.filtered).toBeUndefined()
  })

  it('没有明细时汇总为 0', () => {
    const out = applyFormulas(schema, { lines: [] }, ctx)
    expect(out.total).toBe('0.00')
    expect(out.count).toBe(0)
  })
})

describe('celErrors：明细规则逐行执行，路径为 /lines/i/字段；serverOnly 的规则跳过', () => {
  it('行规则', () => {
    const errs = celErrors(schema, {
      mode: 'create',
      data: {
        lines: [
          { price: '1', qty: 1 },
          { price: '1', qty: 0 },
        ],
      },
      ...ctx,
    })
    expect(errs.map((e) => [e.instancePath, e.message])).toEqual([['/lines/1/qty', '数量须大于 0']])
  })
})
