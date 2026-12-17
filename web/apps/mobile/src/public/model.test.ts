import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { brandVars, codeError, failureKind, formValues, publicRouteOf, statusPath } from './model.ts'

const err = (status: number, code: string, extra: Record<string, unknown> = {}) =>
  new ApiError(status, { code: code as never, message: 'm', retryable: false, ...extra })

describe('公开表单页的纯函数', () => {
  it('brandVars：合法的 #RGB / #RRGGBB 主色才使用', () => {
    expect(brandVars('#0E7C86')).toEqual({ '--pf-primary': '#0E7C86' })
    expect(brandVars('red; background:url(x)')).toEqual({})
    expect(brandVars(undefined)).toEqual({})
  })

  it('failureKind：不存在、过期、已停止、限流、其他', () => {
    expect(failureKind(err(404, 'not_found'))).toBe('notFound')
    expect(failureKind(err(400, 'invalid_input'))).toBe('expired')
    expect(failureKind(err(403, 'forbidden'))).toBe('closed')
    expect(failureKind(err(429, 'rate_limited'))).toBe('other')
    expect(failureKind(new Error('x'))).toBe('other')
  })

  it('codeError：取验证码字段的错误', () => {
    const e = err(422, 'validation_failed', {
      fieldErrors: [{ field: 'code', reason: 'invalid', message: '验证码不正确' }],
    })
    expect(codeError(e)).toBe('验证码不正确')
    expect(codeError(err(422, 'validation_failed'))).toBeUndefined()
  })

  it('formValues：去掉空值', () => {
    expect(formValues({ a: '', b: 'x', c: undefined, d: [], e: 0, f: false })).toEqual({ b: 'x', e: 0, f: false })
  })

  it('statusPath 与 publicRouteOf', () => {
    expect(statusPath('https://h/p/s/abc.def')).toBe('/s/abc.def')
    expect(statusPath('/other')).toBeUndefined()
    expect(publicRouteOf('/p/itsm/repair')).toBe(true)
    expect(publicRouteOf('/p/s/x')).toBe(true)
    expect(publicRouteOf('/m/a/itsm')).toBe(false)
    expect(publicRouteOf('/pp/x')).toBe(false)
  })
})
