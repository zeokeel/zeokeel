// 单据转换（ADR-066）：对话框中的可转明细与提交参数。
import { describe, expect, it } from 'vitest'
import type { NamedAction } from './actions.ts'
import { conversionArgs, conversionRows, conversionUnavailable } from './conversion.ts'

const action: NamedAction = {
  name: 'to_order',
  title: '生成采购订单',
  object: 'purchase_request',
  kind: 'conversion',
  risk: 'low',
  confirm: 'none',
  bulk: false,
  to: 'purchase_order',
  when: "self.state == 'approved'",
  lines: { from: 'lines', to: 'lines', quantity: 'quantity', converted: 'converted_qty' },
}

describe('conversionRows：可转数量 = 数量 − 已转', () => {
  it('列出有剩余的明细，默认本次数量为剩余', () => {
    const rows = conversionRows(action, {
      lines: [
        { id: 'l1', quantity: 10, converted_qty: 4 },
        { id: 'l2', quantity: '5', converted_qty: '5' },
        { id: 'l3', quantity: 2 },
      ],
    })
    expect(rows.map((r) => [r.id, r.total, r.done, r.left, r.qty])).toEqual([
      ['l1', 10, 4, 6, 6],
      ['l3', 2, 0, 2, 2],
    ])
  })

  it('没有数量字段时每行整行转换', () => {
    const a = { ...action, lines: { from: 'lines', to: 'lines' } }
    expect(conversionRows(a, { lines: [{ id: 'l1' }] }).map((r) => r.left)).toEqual([undefined])
  })
})

describe('conversionArgs', () => {
  it('{id, lines: [{source, qty}]}，跳过本次为 0 的行', () => {
    expect(
      conversionArgs('r1', [
        { id: 'l1', qty: 6, left: 6, total: 10, done: 4, row: {} },
        { id: 'l3', qty: 0, left: 2, total: 2, done: 0, row: {} },
      ]),
    ).toEqual({ id: 'r1', lines: [{ source: 'l1', qty: 6 }] })
  })

  it('没有数量时不带 qty；没有明细时只有 id', () => {
    expect(conversionArgs('r1', [{ id: 'l1', row: {} }])).toEqual({ id: 'r1', lines: [{ source: 'l1' }] })
    expect(conversionArgs('r1', undefined)).toEqual({ id: 'r1' })
  })
})

describe('conversionUnavailable：按已保存的单据判断能否转换', async () => {
  const { createCel } = await import('@zeokeel/cel')
  const env = { cel: createCel({ timeZone: 'UTC' }), user: { id: 'u', roles: [], departments: [] }, timeZone: 'UTC' }
  const schema = { type: 'object' as const, properties: { state: { type: 'string' } } }
  it('when 为假时不可用；serverOnly 或求值出错时可用（以服务端为准）', () => {
    expect(conversionUnavailable(action, { state: 'draft' }, schema, env)).toBe(true)
    expect(conversionUnavailable(action, { state: 'approved' }, schema, env)).toBe(false)
    expect(conversionUnavailable({ ...action, whenServerOnly: true }, { state: 'draft' }, schema, env)).toBe(false)
    expect(conversionUnavailable({ ...action, when: 'nope.x' }, {}, schema, env)).toBe(false)
  })
})
