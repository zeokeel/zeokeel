import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ReauthPanel } from './ReauthPanel.tsx'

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

  it('本地用户：只有密码表单', async () => {
    const html = await render({ choices: { password: true, idps: [] }, onSubmit: noop, onCancel: noop })
    expect(html).toContain('type="password"')
    expect(html).not.toContain('通过')
  })
})
