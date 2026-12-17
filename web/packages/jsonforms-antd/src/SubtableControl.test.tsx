// 明细子表控件（第 12.3.3 节）：服务端渲染检查结构、错误标红、合计、只读与行数上限。交互由 Playwright 覆盖。
import { describe, expect, it } from 'vitest'
import { renderForm } from './testing.tsx'
import type { FieldSchema } from './widgets.ts'

const items: FieldSchema = {
  type: 'object',
  required: ['product'],
  properties: {
    product: { type: 'string', title: '产品' },
    qty: { type: 'number', title: '数量' },
    level: { type: 'string', title: '等级', oneOf: [{ const: 'a', title: '一级' }] },
    amount: { type: 'string', title: '金额', 'x-zeokeel-type': 'money', 'x-zeokeel-formula': 'x', readOnly: true },
  },
}
const lines = (extra: Record<string, unknown> = {}): FieldSchema => ({
  type: 'array',
  title: '申请明细',
  items,
  'x-zeokeel-composition': { name: 'lines', maxItems: 2, totals: ['amount'] },
  ...extra,
})
const form = (data: Record<string, unknown>, s: FieldSchema = lines(), more: Record<string, unknown> = {}) =>
  renderForm({
    schema: { type: 'object', properties: { lines: s } },
    uischema: { type: 'Control', scope: '#/properties/lines' },
    data,
    ...more,
  })

describe('明细子表', () => {
  it('渲染表头、行号、行内输入、只读计算列与合计行', async () => {
    const html = await form({
      lines: [
        { id: 'l1', product: '螺丝', qty: 2, level: 'a', amount: '1234.50' },
        { _key: 'n1', product: '螺母', amount: '0.50' },
      ],
    })
    expect(html).toContain('data-widget="subtable"')
    expect(html).toContain('申请明细')
    expect(html).toContain('共 2 行，最多 2 行')
    expect(html).toContain('data-field="lines.0.product"')
    expect(html).toContain('value="螺丝"')
    expect(html).toContain('1,234.50')
    expect(html).toContain('data-total="amount"')
    expect(html).toContain('1,235.00')
    // 达到上限时不能再添加
    expect(html).toMatch(/data-action="add-row"[^>]*disabled|disabled[^>]*data-action="add-row"/)
  })

  it('没有明细时显示空状态与添加按钮', async () => {
    const html = await form({ lines: [] })
    expect(html).toContain('还没有明细')
    expect(html).toContain('data-action="add-row"')
  })

  it('行错误：单元格下显示文案，行标红；明细整体错误显示在表格下方', async () => {
    const err = (instancePath: string, message: string) => ({
      instancePath,
      message,
      keyword: 'server',
      schemaPath: '',
      params: {},
    })
    const html = await form({ lines: [{ product: 'a' }, { product: 'b', qty: 0 }] }, lines(), {
      additionalErrors: [err('/lines/1/qty', '数量须大于 0'), err('/lines', '至少需要 1 行明细')],
    })
    expect(html).toContain('data-cell-error="lines.1.qty"')
    expect(html).toContain('数量须大于 0')
    expect(html).toMatch(/<tr data-row="1" data-row-error/)
    expect(html).not.toMatch(/<tr data-row="0" data-row-error/)
    expect(html).toContain('至少需要 1 行明细')
  })

  it('只读：没有输入框、操作列与添加按钮，显示提示', async () => {
    const html = await form({ lines: [{ product: '螺丝', level: 'a' }] }, lines({ readOnly: true }))
    expect(html).not.toContain('data-action="add-row"')
    expect(html).not.toContain('data-action="remove-row"')
    expect(html).toContain('一级')
    expect(html).toContain('明细当前不能修改')
  })
})
