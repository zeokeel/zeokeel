import { describe, expect, it } from 'vitest'
import { IM_AUTO_LOGIN_KEY, imAutoLoginHref, inAppHref, type LoginIdp, loginHref } from './idp.ts'

const wecom: LoginIdp = {
  id: 'w1',
  name: '企业微信',
  kind: 'wecom',
  loginUrl: '/auth/im/w1/login',
  inApp: true,
  inAppUrl: '/auth/im/w1/login?mode=inapp',
  uaHint: 'wxwork',
}
const feishu: LoginIdp = {
  id: 'f1',
  name: '飞书',
  kind: 'feishu',
  inApp: true,
  inAppUrl: '/auth/im/f1/login?mode=inapp',
  uaHint: 'lark',
}

class MemStorage {
  m = new Map<string, string>()
  getItem(k: string) {
    return this.m.get(k) ?? null
  }
  setItem(k: string, v: string) {
    this.m.set(k, v)
  }
  removeItem(k: string) {
    this.m.delete(k)
  }
}

describe('loginHref（OIDC 与企业微信 / 钉钉 / 飞书，ADR-083）', () => {
  it('站内入口附带 returnTo；IM 关闭扫码时没有入口', () => {
    expect(loginHref(wecom, '/apps/crm')).toBe('/auth/im/w1/login?returnTo=%2Fapps%2Fcrm')
    expect(loginHref({ id: 'o', name: 'o', kind: 'oidc', loginUrl: '/auth/oidc/o/login' }, '/')).toBe(
      '/auth/oidc/o/login?returnTo=%2F',
    )
    expect(loginHref(feishu, '/')).toBeUndefined()
    expect(loginHref({ ...wecom, loginUrl: 'https://evil/auth/im/x' }, '/')).toBeUndefined()
  })
  it('inAppHref 在免登地址后追加 returnTo', () => {
    expect(inAppHref(wecom, '/m/a/crm')).toBe('/auth/im/w1/login?mode=inapp&returnTo=%2Fm%2Fa%2Fcrm')
    expect(inAppHref({ ...wecom, inAppUrl: '//evil/x' }, '/')).toBeUndefined()
    expect(inAppHref({ ...wecom, inApp: false }, '/')).toBeUndefined()
  })
})

describe('imAutoLoginHref（IM 客户端内自动免登，防循环）', () => {
  const wxUA = 'Mozilla/5.0 (iPhone) AppleWebKit wxwork/4.1.0 MicroMessenger/7.0.1'
  it('User-Agent 匹配时返回免登地址，并记下已尝试', () => {
    const s = new MemStorage()
    expect(imAutoLoginHref([feishu, wecom], wxUA, s, '/m/apps', false)).toBe(
      '/auth/im/w1/login?mode=inapp&returnTo=%2Fm%2Fapps',
    )
    expect(s.getItem(IM_AUTO_LOGIN_KEY)).toBe('w1')
    // 同一会话（标签页）只自动跳转一次：免登失败回到登录页时不再跳转
    expect(imAutoLoginHref([wecom], wxUA, s, '/m/apps', false)).toBeUndefined()
  })
  it('登录页带错误、UA 不匹配或未开启免登时不跳转', () => {
    expect(imAutoLoginHref([wecom], wxUA, new MemStorage(), '/', true)).toBeUndefined()
    expect(imAutoLoginHref([wecom], 'Mozilla/5.0 Chrome/130', new MemStorage(), '/', false)).toBeUndefined()
    expect(imAutoLoginHref([{ ...wecom, inApp: false }], wxUA, new MemStorage(), '/', false)).toBeUndefined()
    expect(imAutoLoginHref([feishu], 'Mozilla/5.0 Lark/7.1 Feishu', new MemStorage(), '/', false)).toBe(
      '/auth/im/f1/login?mode=inapp&returnTo=%2F',
    )
  })
  it('没有 sessionStorage（隐私模式）时不自动跳转', () => {
    expect(imAutoLoginHref([wecom], wxUA, undefined, '/', false)).toBeUndefined()
  })
})
