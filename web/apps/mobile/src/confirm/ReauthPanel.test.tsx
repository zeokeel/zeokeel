import { describe, expect, it } from 'vitest'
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
})
