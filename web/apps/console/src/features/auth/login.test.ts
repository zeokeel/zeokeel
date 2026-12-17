import { describe, expect, it } from 'vitest'
import { showPasswordForm } from './LoginPage.tsx'

describe('账号密码登录开关（ADR-423）', () => {
  it('关闭时不显示账号密码表单；没有任何其他登录入口时仍显示（不把人锁在门外）', () => {
    expect(showPasswordForm(true, 2)).toBe(true)
    expect(showPasswordForm(undefined, 0)).toBe(true)
    expect(showPasswordForm(false, 1)).toBe(false)
    expect(showPasswordForm(false, 0)).toBe(true)
  })
})
