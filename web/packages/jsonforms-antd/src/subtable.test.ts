import { describe, expect, it } from 'vitest'
import {
  allowAutoFocus,
  copyRow,
  isComposition,
  moveTarget,
  newRow,
  rowErrors,
  subtableColumns,
  subtableTotals,
} from './subtable.ts'
import type { FieldSchema } from './widgets.ts'

const items: FieldSchema = {
  type: 'object',
  required: ['product', 'quantity'],
  properties: {
    product: { type: 'string', format: 'uuid', title: '产品', 'x-zeokeel-ref': { object: 'product' } },
    quantity: { type: 'number', title: '数量' },
    price: { type: 'string', title: '单价', 'x-zeokeel-type': 'money' },
    subtotal: { type: 'string', title: '小计', 'x-zeokeel-type': 'money', 'x-zeokeel-formula': 'x', readOnly: true },
    photo: { type: 'string', format: 'uuid', title: '照片', 'x-zeokeel-type': 'file' },
    note: { type: 'string', title: '备注', readOnly: true },
  },
}
const lines: FieldSchema = {
  type: 'array',
  items,
  'x-zeokeel-composition': { name: 'lines', maxItems: 3, totals: ['subtotal', 'quantity'] },
}

describe('isComposition', () => {
  it('带 x-zeokeel-composition 的数组', () => {
    expect(isComposition(lines)).toBe(true)
    expect(isComposition({ type: 'array', items: { type: 'string' } })).toBe(false)
  })
})

describe('subtableColumns：明细列', () => {
  it('按字段顺序；附件、富文本、JSON 不进子表；只读与计算字段不可编辑', () => {
    const cols = subtableColumns(lines)
    expect(cols.map((c) => [c.name, c.title, c.required, c.editable])).toEqual([
      ['product', '产品', true, true],
      ['quantity', '数量', true, true],
      ['price', '单价', false, true],
      ['subtotal', '小计', false, false],
      ['note', '备注', false, false],
    ])
    expect(cols.find((c) => c.name === 'quantity')?.numeric).toBe(true)
    expect(cols.find((c) => c.name === 'product')?.numeric).toBe(false)
  })
})

describe('rowErrors：错误按行、字段分组', () => {
  it('instancePath /lines/i/字段；required 归到缺失字段；/lines 为明细整体', () => {
    const r = rowErrors('lines', [
      { instancePath: '/lines/1/quantity', message: '必须大于 0', keyword: 'x', schemaPath: '', params: {} },
      {
        instancePath: '/lines/1',
        message: '必填',
        keyword: 'required',
        schemaPath: '',
        params: { missingProperty: 'product' },
      },
      { instancePath: '/lines', message: '至少 1 行', keyword: 'x', schemaPath: '', params: {} },
      { instancePath: '/title', message: '必填', keyword: 'x', schemaPath: '', params: {} },
      { instancePath: '/lines2/0/a', message: '别的', keyword: 'x', schemaPath: '', params: {} },
    ])
    expect(r.table).toEqual(['至少 1 行'])
    expect(r.rows.get(1)).toEqual({ quantity: ['必须大于 0'], product: ['必填'] })
    expect(r.rows.size).toBe(1)
  })
})

describe('subtableTotals：合计（预估）', () => {
  it('十进制字符串精确求和，数字直接相加；忽略空值', () => {
    expect(
      subtableTotals(
        subtableColumns(lines),
        ['subtotal', 'quantity'],
        [{ subtotal: '0.10', quantity: 1.5 }, { subtotal: '0.20', quantity: 2 }, { subtotal: undefined }],
      ),
    ).toEqual({ subtotal: '0.30', quantity: 3.5 })
  })
})

describe('行操作', () => {
  it('newRow 带唯一行键；copyRow 去掉 id、row_version 并换新行键', () => {
    const a = newRow()
    const b = newRow()
    expect(typeof a._key).toBe('string')
    expect(a._key).not.toBe(b._key)
    const c = copyRow({ id: 'l1', row_version: 2, _key: 'x', product: 'p1' })
    expect(c.product).toBe('p1')
    expect(c.id).toBeUndefined()
    expect(c.row_version).toBeUndefined()
    expect(c._key).not.toBe('x')
  })

  it('moveTarget：回车到下一行（最后一行时新增）；Shift+回车到上一行', () => {
    expect(moveTarget(0, 3, false, true)).toEqual({ row: 1, add: false })
    expect(moveTarget(2, 3, false, true)).toEqual({ row: 3, add: true })
    expect(moveTarget(2, 3, false, false)).toBeUndefined()
    expect(moveTarget(1, 3, true, true)).toEqual({ row: 0, add: false })
    expect(moveTarget(0, 3, true, true)).toBeUndefined()
  })

  it('allowAutoFocus：焦点已在别的可编辑控件时不抢（快速录入不会被写进旧单元格）', () => {
    expect(allowAutoFocus(null)).toBe(true)
    // 刚点 "添加一行" / "复制" 按钮：焦点在按钮（不可编辑）→ 聚焦新行
    expect(allowAutoFocus({ editable: false, isTarget: false, isFrom: false })).toBe(true)
    // 焦点已经在目标输入上：可以重新聚焦 / 全选
    expect(allowAutoFocus({ editable: true, isTarget: true, isFrom: false })).toBe(true)
    // 回车移动：焦点仍在发起本次动作的输入上
    expect(allowAutoFocus({ editable: true, isTarget: false, isFrom: true })).toBe(true)
    // 焦点已被移到别的可编辑控件（例如刚点进新行的数量格）：不抢
    expect(allowAutoFocus({ editable: true, isTarget: false, isFrom: false })).toBe(false)
  })
})
