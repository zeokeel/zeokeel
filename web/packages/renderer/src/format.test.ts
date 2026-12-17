import { describe, expect, it } from 'vitest'
import { formatAt, formatValue } from './format.ts'
import type { FieldMeta } from './schema.ts'

function field(partial: Partial<FieldMeta>): FieldMeta {
  return {
    name: 'f',
    title: 'F',
    type: 'text',
    access: 'read',
    required: false,
    readOnly: false,
    options: [],
    schema: { type: 'string' },
    ...partial,
  }
}

const opts = { locale: 'zh-CN', timeZone: 'Asia/Shanghai', yes: '是', no: '否' }

describe('formatValue', () => {
  it('空值显示为空字符串', () => {
    expect(formatValue(field({}), undefined, opts)).toBe('')
    expect(formatValue(field({}), null, opts)).toBe('')
  })

  it('文本原样', () => {
    expect(formatValue(field({}), '<b>x</b>', opts)).toBe('<b>x</b>')
  })

  it('枚举显示选项标题，未知值原样', () => {
    const f = field({ type: 'enum', options: [{ value: 'won', title: '赢单' }] })
    expect(formatValue(f, 'won', opts)).toBe('赢单')
    expect(formatValue(f, 'other', opts)).toBe('other')
  })

  it('多选用顿号连接', () => {
    const f = field({
      type: 'multienum',
      options: [
        { value: 'a', title: '甲' },
        { value: 'b', title: '乙' },
      ],
    })
    expect(formatValue(f, ['a', 'b'], opts)).toBe('甲、乙')
  })

  it('布尔', () => {
    const f = field({ type: 'boolean' })
    expect(formatValue(f, true, opts)).toBe('是')
    expect(formatValue(f, false, opts)).toBe('否')
  })

  it('金额与小数按十进制字符串格式化，不经过浮点；金额带币种符号（缺省人民币，ADR-128）', () => {
    const f = field({ type: 'money', schema: { type: 'string', 'x-zeokeel-scale': 2 } })
    expect(formatValue(f, '1234567.5', opts)).toBe('¥1,234,567.50')
    expect(formatValue(f, '12345678901234567.89', opts)).toBe('¥12,345,678,901,234,567.89')
    expect(formatValue(f, '-3', opts)).toBe('-¥3.00')
    expect(formatValue(f, 0, opts)).toBe('¥0.00')
    expect(formatValue(field({ type: 'decimal' }), '0.000001', opts)).toBe('0.000001')
  })

  it('金额字段 x-zeokeel-ui.currency 指定币种（ISO 4217），按 locale 显示符号', () => {
    const usd = field({
      type: 'money',
      schema: { type: 'string', 'x-zeokeel-scale': 2, 'x-zeokeel-ui': { currency: 'USD' } },
    })
    expect(formatValue(usd, '1200', opts)).toBe('$1,200.00')
    expect(formatValue(usd, '1200', { ...opts, locale: 'en-US' })).toBe('$1,200.00')
    const bad = field({ type: 'money', schema: { type: 'string', 'x-zeokeel-ui': { currency: 'xx' } } })
    expect(formatValue(bad, '5', opts)).toBe('¥5.00')
  })

  it('非法十进制字符串原样显示', () => {
    expect(formatValue(field({ type: 'money' }), 'abc', opts)).toBe('abc')
  })

  it('整数', () => {
    expect(formatValue(field({ type: 'integer' }), 1234, opts)).toBe('1,234')
  })

  it('百分比', () => {
    expect(formatValue(field({ type: 'percent' }), 0.125, opts)).toBe('12.5%')
  })

  it('日期时间按用户时区', () => {
    expect(formatValue(field({ type: 'datetime' }), '2026-12-10T02:30:00Z', opts)).toBe('2026/12/10 10:30:00')
  })

  it('日期与时间原样', () => {
    expect(formatValue(field({ type: 'date' }), '2026-12-10', opts)).toBe('2026-12-10')
    expect(formatValue(field({ type: 'time' }), '09:00:00', opts)).toBe('09:00:00')
  })

  it('展开的引用显示标题', () => {
    const f = field({ type: 'ref' })
    expect(formatValue(f, { id: 'r1', title: '某客户' }, opts)).toBe('某客户')
    expect(formatValue(f, 'r1', opts)).toBe('r1')
  })

  it('富文本只显示纯文本', () => {
    expect(formatValue(field({ type: 'richtext' }), '<p>你好<script>x</script><b>世界</b></p>', opts)).toBe('你好世界')
  })

  it('JSON 序列化', () => {
    expect(formatValue(field({ type: 'json' }), { a: 1 }, opts)).toBe('{"a":1}')
  })
})

describe('formatAt', () => {
  it('按时区显示到分钟；空值为空串；无法解析时原样', () => {
    expect(formatAt('2026-12-01T08:05:00Z', { locale: 'zh-CN', timeZone: 'Asia/Shanghai' })).toBe('2026/12/01 16:05')
    expect(formatAt(undefined, { locale: 'zh-CN', timeZone: 'UTC' })).toBe('')
    expect(formatAt('x', { locale: 'zh-CN', timeZone: 'UTC' })).toBe('x')
  })
})
