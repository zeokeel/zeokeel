import { createCel } from '@zeokeel/cel'
import { describe, expect, it } from 'vitest'
import { applyFormulas } from './formula.ts'
import type { ObjectSchema } from './schema.ts'

const cel = createCel({ timeZone: 'Asia/Shanghai' })
const user = { id: 'u1', roles: [], departments: [] }
const now = new Date('2026-12-10T00:00:00Z')

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    price: { type: 'string', 'x-zeokeel-type': 'money', 'x-zeokeel-scale': 2 },
    qty: { type: 'integer' },
    subtotal: {
      type: 'string',
      readOnly: true,
      'x-zeokeel-type': 'money',
      'x-zeokeel-scale': 2,
      'x-zeokeel-formula': 'self.price * double(self.qty)',
    },
    label: { type: 'string', readOnly: true, 'x-zeokeel-formula': "string(self.qty) + ' 件'" },
    n2: { type: 'integer', readOnly: true, 'x-zeokeel-formula': 'self.qty * 2' },
  },
}

describe('applyFormulas（表单中实时预览计算字段，第 12.3.3 节）', () => {
  it('money 按 scale 银行家舍入后写为十进制字符串', () => {
    const out = applyFormulas(schema, { price: '0.125', qty: 2 }, { cel, user, now, timeZone: 'UTC' })
    expect(out.subtotal).toBe('0.25')
    const out2 = applyFormulas(schema, { price: '1.005', qty: 1 }, { cel, user, now, timeZone: 'UTC' })
    expect(out2.subtotal).toBe('1.00')
  })

  it('字符串与整数结果', () => {
    const out = applyFormulas(schema, { price: '1', qty: 3 }, { cel, user, now, timeZone: 'UTC' })
    expect(out.label).toBe('3 件')
    expect(out.n2).toBe(6)
  })

  it('求值出错时字段为空（与后端写 NULL 一致，第 5.15.1 节）', () => {
    const out = applyFormulas(schema, { subtotal: '9', label: 'x' }, { cel, user, now, timeZone: 'UTC' })
    expect(out.subtotal).toBeUndefined()
    expect(out.label).toBeUndefined()
  })

  it('不修改输入；没有公式时原样返回', () => {
    const data = { price: '1', qty: 1 }
    applyFormulas(schema, data, { cel, user, now, timeZone: 'UTC' })
    expect(data).toEqual({ price: '1', qty: 1 })
    const plain: ObjectSchema = { type: 'object', properties: { a: { type: 'string' } } }
    const d2 = { a: 'x' }
    expect(applyFormulas(plain, d2, { cel, user, now, timeZone: 'UTC' })).toBe(d2)
  })
})
