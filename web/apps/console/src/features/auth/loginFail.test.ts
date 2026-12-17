import { describe, expect, it } from 'vitest'
import { resetAfterFail } from './loginFail.ts'

describe('登录失败后的表单重置（第八轮审计）', () => {
  it('清空指定字段并聚焦该输入框；用户名等其他字段不动', () => {
    const fields: Record<string, unknown> = { username: 'admin', password: 'wrong-password' }
    let focused = 0
    resetAfterFail(
      {
        setFieldValue: (k, v) => {
          fields[k] = v
        },
      },
      'password',
      {
        focus: () => {
          focused++
        },
      },
    )
    expect(fields).toEqual({ username: 'admin', password: '' })
    expect(focused).toBe(1)
  })
  it('没有表单实例或输入框时不报错', () => {
    expect(() => resetAfterFail(undefined, 'password', null)).not.toThrow()
    const calls: unknown[] = []
    resetAfterFail({ setFieldValue: (k, v) => calls.push([k, v]) }, 'code', undefined)
    expect(calls).toEqual([['code', '']])
  })
})
