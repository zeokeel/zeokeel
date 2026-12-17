import { describe, expect, it } from 'vitest'
import { idOf } from './ids.ts'

describe('idOf（字段值 → 记录 ID）', () => {
  it('字符串 ID 与非空对象 { id } 都转成字符串', () => {
    expect(idOf('r1')).toBe('r1')
    expect(idOf({ id: 'r2', title: '客户 A' })).toBe('r2')
    expect(idOf({ id: 3 })).toBe('3')
  })

  it('空串、空值与无 id 的值返回 undefined', () => {
    expect(idOf('')).toBeUndefined()
    expect(idOf(null)).toBeUndefined()
    expect(idOf(undefined)).toBeUndefined()
    expect(idOf(1)).toBeUndefined()
    expect(idOf({ title: 'x' })).toBeUndefined()
  })
})
