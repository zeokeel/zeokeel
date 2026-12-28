import { describe, expect, it } from 'vitest'
import { oidcCallbackUrl, oidcForm, oidcInput } from './oidcIdp.ts'
import { ldapForm, ldapInput } from './org.ts'

describe('OIDC 身份源结构化表单（ADR-550：不再手写 JSON）', () => {
  it('新建：默认 scopes 与空值；生成的配置只含填写的项', () => {
    const f = oidcForm({})
    expect(f.scopes).toBe('openid profile email')
    expect(f.linkEmail).toBe(false)
    const cfg = oidcInput({ ...f, issuer: ' https://sso.corp.com/realms/a ', clientId: 'zeokeel', linkEmail: true }, {})
    expect(cfg).toEqual({
      issuer: 'https://sso.corp.com/realms/a',
      clientId: 'zeokeel',
      linkEmail: true,
    })
  })

  it('往返：声明映射、端点、CA 证书、关联规则；保留表单没有的项', () => {
    const original = {
      issuer: 'https://idp.example.com',
      clientId: 'c1',
      scopes: ['openid', 'email'],
      tokenAuthMethod: 'client_secret_post',
      useUserInfo: true,
      existingUsersOnly: true,
      linkUsername: true,
      caCert: '-----BEGIN CERTIFICATE-----\nAA\n-----END CERTIFICATE-----',
      claims: { subject: 'oid', username: 'upn', email: 'mail', emailVerified: 'mail_ok', name: 'cn' },
      endpoints: {
        authorizationEndpoint: 'https://idp.example.com/a',
        tokenEndpoint: 'https://idp.example.com/t',
        jwksUri: 'https://idp.example.com/k',
        idTokenSigningAlgValuesSupported: ['RS256'],
      },
      futureOption: 1,
    }
    const f = oidcForm(original)
    expect(f.usernameClaim).toBe('upn')
    expect(f.subjectClaim).toBe('oid')
    expect(f.manualEndpoints).toBe(true)
    expect(oidcInput(f, original)).toEqual(original)
  })

  it('清空可选项时删除对应键；关闭手工端点时删除 endpoints', () => {
    const original = {
      issuer: 'https://i',
      clientId: 'c',
      claims: { username: 'upn' },
      endpoints: { tokenEndpoint: 'x' },
    }
    const f = { ...oidcForm(original), usernameClaim: '', manualEndpoints: false }
    const out = oidcInput(f, original)
    expect(out.claims).toBeUndefined()
    expect(out.endpoints).toBeUndefined()
  })

  it('回调地址：保存后才有身份源 ID', () => {
    expect(oidcCallbackUrl('https://zk.corp.com/', 'id-1')).toBe('https://zk.corp.com/auth/oidc/id-1/callback')
    expect(oidcCallbackUrl('https://zk.corp.com', undefined)).toBeUndefined()
  })
})

describe('LDAP 表单的账号关联与 CA 证书（ADR-550）', () => {
  it('往返 linkEmail / linkUsername / existingUsersOnly / emailVerified / caCert', () => {
    const original = {
      url: 'ldaps://dc.corp.com',
      baseDn: 'dc=corp,dc=com',
      attributes: {},
      linkEmail: true,
      emailVerified: true,
      existingUsersOnly: true,
      caCert: 'PEM',
    }
    const f = ldapForm(original, null)
    expect(f.linkEmail).toBe(true)
    expect(f.caCert).toBe('PEM')
    expect(ldapInput(f, original).config).toEqual({ ...original, departmentFrom: 'ou' })
    const off = ldapInput(
      { ...f, linkEmail: false, emailVerified: false, existingUsersOnly: false, caCert: '' },
      original,
    ).config
    expect(off.linkEmail).toBeUndefined()
    expect(off.caCert).toBeUndefined()
    expect(off.existingUsersOnly).toBeUndefined()
  })
})

describe('没有改动的配置不改写', () => {
  it('原配置没有 scopes、表单仍是默认值时保存不补写 scopes', () => {
    const original = { issuer: 'https://open.work.weixin.qq.com', clientId: 'ww-app' }
    expect(oidcInput(oidcForm(original), original)).toEqual(original)
  })
  it('原配置没有 scopes、管理员改了 scopes 时写入', () => {
    const original = { issuer: 'https://idp.example', clientId: 'c' }
    expect(oidcInput({ ...oidcForm(original), scopes: 'openid email' }, original).scopes).toEqual(['openid', 'email'])
  })
  it('原配置写了 scopes 时照常保存（即使等于默认值）', () => {
    const original = { issuer: 'https://idp.example', clientId: 'c', scopes: ['openid', 'profile', 'email'] }
    expect(oidcInput(oidcForm(original), original).scopes).toEqual(['openid', 'profile', 'email'])
  })
})

