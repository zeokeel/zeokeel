import { describe, expect, it } from 'vitest'
import { asNumber, asString, idem, isEmptyValue, isRecord, isUuid, UUID_RE } from './json.ts'

describe('isRecord（普通对象守卫）', () => {
  it('只接受非 null、非数组的对象', () => {
    expect(isRecord({})).toBe(true)
    expect(isRecord({ a: 1 })).toBe(true)
    expect(isRecord(Object.create(null))).toBe(true)
    expect(isRecord(null)).toBe(false)
    expect(isRecord(undefined)).toBe(false)
    expect(isRecord([])).toBe(false)
    expect(isRecord([1])).toBe(false)
    expect(isRecord('x')).toBe(false)
    expect(isRecord(1)).toBe(false)
    expect(isRecord(true)).toBe(false)
    expect(isRecord(() => {})).toBe(false)
  })
})

describe('asNumber（有限数字，带可选回退）', () => {
  it('只接受有限数字；其余返回 undefined 或回退值', () => {
    expect(asNumber(0)).toBe(0)
    expect(asNumber(-1.5)).toBe(-1.5)
    expect(asNumber(Number.NaN)).toBeUndefined()
    expect(asNumber(Number.POSITIVE_INFINITY)).toBeUndefined()
    expect(asNumber('12')).toBeUndefined()
    expect(asNumber(null)).toBeUndefined()
    expect(asNumber(undefined, 7)).toBe(7)
    expect(asNumber(Number.NaN, 0)).toBe(0)
    expect(asNumber(3, 7)).toBe(3)
  })
})

describe('asString（字符串，带可选回退）', () => {
  it('只接受字符串；其余返回 undefined 或回退值', () => {
    expect(asString('')).toBe('')
    expect(asString('a')).toBe('a')
    expect(asString(1)).toBeUndefined()
    expect(asString(null)).toBeUndefined()
    expect(asString({})).toBeUndefined()
    expect(asString(null, '')).toBe('')
    expect(asString('x', '')).toBe('x')
  })
})

describe('isEmptyValue（空值口径）', () => {
  it('null、undefined、空串、空数组为空；0、false、空白串、对象不为空', () => {
    for (const v of [null, undefined, '', []]) expect(isEmptyValue(v)).toBe(true)
    for (const v of [0, false, ' ', [0], {}, Number.NaN]) expect(isEmptyValue(v)).toBe(false)
  })
})

describe('UUID_RE / isUuid', () => {
  it('匹配 8-4-4-4-12 十六进制（大小写不敏感），其余不匹配', () => {
    const id = '123e4567-e89b-12d3-a456-426614174000'
    expect(UUID_RE.test(id)).toBe(true)
    expect(UUID_RE.test(id.toUpperCase())).toBe(true)
    expect(isUuid(id)).toBe(true)
    expect(isUuid(id.toUpperCase())).toBe(true)
    expect(isUuid('123e4567e89b12d3a456426614174000')).toBe(false)
    expect(isUuid('123e4567-e89b-12d3-a456-42661417400g')).toBe(false)
    expect(isUuid('123e4567-e89b-12d3-a456-426614174000 ')).toBe(false)
    expect(isUuid(null)).toBe(false)
    expect(isUuid(1)).toBe(false)
  })
})

describe('idem（幂等键）', () => {
  it('返回随机 UUID 的 idempotencyKey，每次不同', () => {
    const a = idem()
    const b = idem()
    expect(isUuid(a.idempotencyKey)).toBe(true)
    expect(isUuid(b.idempotencyKey)).toBe(true)
    expect(a.idempotencyKey).not.toBe(b.idempotencyKey)
  })
})
