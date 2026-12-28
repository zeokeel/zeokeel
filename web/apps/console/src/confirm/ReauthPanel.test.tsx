import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ReauthPanel, reauthErrorKey } from './ReauthPanel.tsx'

async function render(props: Parameters<typeof ReauthPanel>[0]): Promise<string> {
  const i18n = await createI18n('zh-CN')
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <ReauthPanel {...props} />
    </I18nextProvider>,
  )
}

const noop = () => {}

describe('重新验证（第 9.2.4 节，ADR-089）', () => {
  it('IM / OIDC 用户：显示身份源入口，没有密码表单', async () => {
    const html = await render({
      choices: {
        password: false,
        idps: [
          {
            id: 'i1',
            name: '企业微信',
            kind: 'wecom',
            url: '/auth/im/i1/reauth',
            href: '/auth/im/i1/reauth?returnTo=%2Fconfirm%2Fc1',
          },
        ],
      },
      onSubmit: noop,
      onCancel: noop,
    })
    expect(html).toContain('通过企业微信重新验证')
    expect(html).toContain('href="/auth/im/i1/reauth?returnTo=%2Fconfirm%2Fc1"')
    expect(html).not.toContain('type="password"')
  })

  it('有通行密钥：显示「用通行密钥验证」（单点登录用户的备用方式，ADR-550）', async () => {
    const html = await render({
      choices: { password: false, idps: [], webauthn: true },
      onSubmit: noop,
      onCancel: noop,
      onPasskey: noop,
    })
    expect(html).toContain('data-action="reauth-passkey"')
    expect(html).toContain('用通行密钥验证')
  })

  it('身份源验证失败的原因分别提示（ADR-550）', async () => {
    const i18n = await createI18n('zh-CN')
    expect(i18n.t(reauthErrorKey('no_auth_time'))).toContain('auth_time')
    expect(i18n.t(reauthErrorKey('idp_unavailable'))).toContain('连不上')
    expect(reauthErrorKey('stale')).toBe('confirm.reauthFailed')
    expect(reauthErrorKey(null)).toBe('confirm.reauthFailed')
  })

  it('本地用户：只有密码表单', async () => {
    const html = await render({ choices: { password: true, idps: [] }, onSubmit: noop, onCancel: noop })
    expect(html).toContain('type="password"')
    expect(html).not.toContain('通过')
  })
})
