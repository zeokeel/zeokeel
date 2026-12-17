import { describe, expect, it } from 'vitest'
import { formatJson, fromDateInput, fromIntegerInput, parseJsonInput, toDateInput } from './values.ts'

describe('日期、日期时间、时间的 JSON 表示（第 5.5.4 节）', () => {
  it('date：YYYY-MM-DD 往返', () => {
    const d = toDateInput('date', '2026-12-10')
    expect(d?.format('YYYY-MM-DD')).toBe('2026-12-10')
    expect(fromDateInput('date', d ?? null)).toBe('2026-12-10')
  })

  it('datetime：输出 RFC 3339（UTC）', () => {
    const d = toDateInput('datetime', '2026-12-10T08:00:00+08:00')
    expect(fromDateInput('datetime', d ?? null)).toBe('2026-12-10T00:00:00.000Z')
  })

  it('time：HH:mm:ss 往返', () => {
    const d = toDateInput('time', '09:30:15')
    expect(fromDateInput('time', d ?? null)).toBe('09:30:15')
  })

  it('空值与无效值', () => {
    expect(toDateInput('date', undefined)).toBeUndefined()
    expect(toDateInput('date', 'x')).toBeUndefined()
    expect(fromDateInput('date', null)).toBeUndefined()
  })
})

describe('JSON 字段', () => {
  it('parseJsonInput 只接受对象', () => {
    expect(parseJsonInput('{"a":1}')).toEqual({ ok: true, value: { a: 1 } })
    expect(parseJsonInput('')).toEqual({ ok: true, value: undefined })
    expect(parseJsonInput('[1]').ok).toBe(false)
    expect(parseJsonInput('{').ok).toBe(false)
  })

  it('formatJson 缩进两格', () => {
    expect(formatJson({ a: 1 })).toBe('{\n  "a": 1\n}')
    expect(formatJson(undefined)).toBe('')
  })
})

describe('整数输入', () => {
  it('只接受安全整数', () => {
    expect(fromIntegerInput(3)).toBe(3)
    expect(fromIntegerInput(null)).toBeUndefined()
    expect(fromIntegerInput(1.5)).toBe(1.5)
    expect(fromIntegerInput('7')).toBe(7)
  })
})
