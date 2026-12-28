import { reauthErrorKey } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { createMobileI18n } from '../pwa/i18n.ts'
import { renderHtml } from '../testing.tsx'
import { ReauthPanel } from './ReauthPanel.tsx'

const noop = () => {}

describe('重新验证（移动端，第 9.2.4 节，ADR-089）', () => {
  it('IM / OIDC 用户：身份源入口，没有密码表单', async () => {
    const html = await renderHtml(
      <ReauthPanel
        choices={{
          password: false,
          idps: [
            {
              id: 'i1',
              name: '钉钉',
              kind: 'dingtalk',
              url: '/auth/im/i1/reauth',
              href: '/auth/im/i1/reauth?returnTo=%2Fm%2Fconfirm%2Fc1',
            },
          ],
        }}
        onSubmit={noop}
        onCancel={noop}
      />,
    )
    expect(html).toContain('通过钉钉重新验证')
    expect(html).toContain('href="/auth/im/i1/reauth?returnTo=%2Fm%2Fconfirm%2Fc1"')
    expect(html).not.toContain('type="password"')
  })

  it('本地用户：密码表单', async () => {
    const html = await renderHtml(
      <ReauthPanel choices={{ password: true, idps: [] }} onSubmit={noop} onCancel={noop} />,
    )
    expect(html).toContain('type="password"')
    expect(html).not.toContain('通过')
  })

  it('注册过通行密钥：显示 "用通行密钥验证"（ADR-551）；浏览器不支持（没有 onPasskey）时不显示', async () => {
    const choices = { password: true, idps: [], webauthn: true }
    const html = await renderHtml(<ReauthPanel choices={choices} onSubmit={noop} onCancel={noop} onPasskey={noop} />)
    expect(html).toContain('data-action="reauth-passkey"')
    expect(html).toContain('用通行密钥验证')
    expect(await renderHtml(<ReauthPanel choices={choices} onSubmit={noop} onCancel={noop} />)).not.toContain(
      'reauth-passkey',
    )
    const none = { password: true, idps: [], webauthn: false }
    expect(
      await renderHtml(<ReauthPanel choices={none} onSubmit={noop} onCancel={noop} onPasskey={noop} />),
    ).not.toContain('reauth-passkey')
  })

  it('身份源重新验证失败按原因提示（ADR-550）', async () => {
    const i18n = await createMobileI18n('zh-CN')
    expect(i18n.t(reauthErrorKey('no_auth_time'))).toContain('auth_time')
    expect(i18n.t(reauthErrorKey('idp_unavailable'))).toContain('连不上')
    expect(reauthErrorKey('stale')).toBe('confirm.reauthFailed')
  })
})
