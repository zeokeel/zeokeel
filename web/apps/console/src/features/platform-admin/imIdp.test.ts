import { describe, expect, it } from 'vitest'
import { imCallbackUrl, imIdpForm, imIdpInput, imTrustedHost, isImKind } from './imIdp.ts'

describe('企业微信 / 钉钉 / 飞书身份源表单（ADR-083、084、085）', () => {
  it('新建：默认开启扫码与客户端内免登，不开工作通知；同步提供方与类型同名', () => {
    const f = imIdpForm('feishu', {}, null)
    expect(f.qrLogin).toBe(true)
    expect(f.inAppLogin).toBe(true)
    expect(f.messaging).toBe(false)
    expect(f.domain).toBe('feishu')
    expect(f.subjectField).toBe('user_id')
    const out = imIdpInput('feishu', { ...f, clientId: ' cli_x ', appSecret: 'a1', syncEnabled: true }, {})
    expect(out.config).toMatchObject({ clientId: 'cli_x', domain: 'feishu', subjectField: 'user_id', qrLogin: true })
    expect(out.config).not.toHaveProperty('agentId')
    expect(out.secret).toBe('{"app":"a1"}')
    expect(out.sync).toEqual({ provider: 'feishu', enabled: true, handoverTo: 'none', managerFrom: 'explicit' })
  })
  it('企业微信：agentId、通讯录 Secret 与工作通知类别', () => {
    const f = imIdpForm(
      'wecom',
      { clientId: 'ww', agentId: '1000002', messaging: true, messageKinds: ['approval'] },
      null,
    )
    expect(f.messageKinds).toEqual(['approval'])
    const out = imIdpInput(
      'wecom',
      { ...f, appSecret: 'app', contactSecret: 'contact', linkEmail: true },
      { clientId: 'ww', extra: 'kept' },
    )
    expect(out.config).toMatchObject({
      clientId: 'ww',
      agentId: '1000002',
      messaging: true,
      messageKinds: ['approval'],
    })
    expect(out.config).toHaveProperty('extra', 'kept')
    expect(out.config).not.toHaveProperty('domain')
    expect(out.secret).toBe('{"app":"app","contact":"contact"}')
    expect(out.sync).toBeNull()
  })
  it('编辑时密钥留空表示不修改；读回已有同步设置', () => {
    const f = imIdpForm(
      'dingtalk',
      { clientId: 'k' },
      {
        provider: 'dingtalk',
        enabled: true,
        schedule: '0 3 * * *',
        handoverTo: 'manager',
      },
    )
    expect(f.syncEnabled).toBe(true)
    expect(f.schedule).toBe('0 3 * * *')
    expect(f.handoverTo).toBe('manager')
    const out = imIdpInput('dingtalk', f, { clientId: 'k' })
    expect(out.secret).toBeUndefined()
    expect(out.sync).toMatchObject({
      provider: 'dingtalk',
      enabled: true,
      schedule: '0 3 * * *',
      handoverTo: 'manager',
    })
  })
  it('回调地址与可信域名', () => {
    expect(imCallbackUrl('https://paas.example.com', 'abc')).toBe('https://paas.example.com/auth/im/abc/callback')
    expect(imCallbackUrl('https://paas.example.com', undefined)).toBeUndefined()
    expect(imTrustedHost('https://paas.example.com:8443')).toBe('paas.example.com:8443')
    expect(isImKind('wecom')).toBe(true)
    expect(isImKind('oidc')).toBe(false)
  })
})
