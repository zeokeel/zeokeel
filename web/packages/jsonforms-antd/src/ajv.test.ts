import { describe, expect, it } from 'vitest'
import { createAjv } from './ajv.ts'

describe('createAjv（ajv/dist/2020 + ajv-formats，第 12.3.3 节、第 5.5.2 节）', () => {
  const ajv = createAjv()

  it.each([
    ['date', '2026-12-10', '2026-13-01'],
    ['date-time', '2026-12-10T08:00:00+08:00', '2026-12-10 08:00'],
    ['time', '09:30:00', '09:30:00Z'],
    ['uuid', '0193a1b2-0000-7000-8000-000000000001', 'not-a-uuid'],
    ['email', 'a@b.cn', 'a@'],
    ['uri', 'https://example.com/x', 'not a uri'],
  ])('format %s 作为断言', (format, ok, bad) => {
    const v = ajv.compile({ type: 'string', format })
    expect(v(ok)).toBe(true)
    expect(v(bad)).toBe(false)
  })

  it('平台扩展关键字 x-zeokeel-* 不报错', () => {
    expect(() =>
      ajv.compile({
        type: 'object',
        properties: { a: { type: 'string', 'x-zeokeel-id': 'fld_1', 'x-zeokeel-type': 'money', 'x-zeokeel-ui': {} } },
        'x-zeokeel-validations': [],
      }),
    ).not.toThrow()
  })

  it('使用 JSON Schema 2020-12 方言', () => {
    const v = ajv.compile({ type: 'array', prefixItems: [{ type: 'string' }], items: false })
    expect(v(['a'])).toBe(true)
    expect(v(['a', 'b'])).toBe(false)
  })

  it('收集全部错误（allErrors）', () => {
    const v = ajv.compile({
      type: 'object',
      properties: { a: { type: 'string', minLength: 3 }, b: { type: 'integer' } },
      required: ['c'],
    })
    v({ a: 'x', b: 1.5 })
    expect(v.errors?.length).toBe(3)
  })
})

describe('平台 time 格式（HH:MM:SS，不带时区）', () => {
  it('接受 HH:MM:SS，拒绝带时区或越界的值', () => {
    const ajv = createAjv()
    const v = ajv.compile({ type: 'string', format: 'time' })
    for (const ok of ['00:00:00', '09:30:00', '23:59:59']) expect(v(ok)).toBe(true)
    for (const bad of ['09:30:00Z', '09:30:00+08:00', '24:00:00', '9:30:00', '09:30', '09:30:00.5'])
      expect(v(bad)).toBe(false)
  })
})
