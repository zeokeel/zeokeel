import { I18nextProvider } from '@zeokeel/i18n'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { createConsoleI18n } from '../../shared/i18n.ts'
import { LoginLayout } from './LoginLayout.tsx'

async function render(lang: string): Promise<string> {
  const i18n = await createConsoleI18n(lang)
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <LoginLayout>
        <form data-testid="login-form" />
      </LoginLayout>
    </I18nextProvider>,
  )
}

describe('登录页布局（左侧品牌大图，右侧登录框）', () => {
  it('左侧为品牌区，右侧放登录表单', async () => {
    const html = await render('zh-CN')
    const hero = html.indexOf('data-region="login-hero"')
    const panel = html.indexOf('data-region="login-panel"')
    expect(hero).toBeGreaterThan(-1)
    expect(panel).toBeGreaterThan(hero)
    expect(html.indexOf('data-testid="login-form"')).toBeGreaterThan(panel)
  })

  it('品牌区只用平台名称与平台文案，不暴露应用信息（第 12.12.1 节）', async () => {
    const html = await render('zh-CN')
    expect(html).toContain('ZeoKeel')
    expect(html).toContain('按你的流程长出来的系统')
    expect(html).toContain('懂业务就够了。说清你想要什么，剩下的交给内置 AI。')
    expect(html).not.toContain('企业缺什么')
    expect(html).toContain('私有化部署')
    // 品牌 logo 用品牌目录派生的同源静态 SVG（brand/logo.svg，CSP img-src 'self' data:）；其余插图是内联 SVG
    expect(html).toContain('src="/logo.svg"')
    expect(html).not.toContain('viewBox="0 0 28 28"')
    expect(html).toContain('<svg')
    expect(html).not.toMatch(/src="https?:/)
  })

  it('英文界面使用英文文案', async () => {
    const html = await render('en-US')
    expect(html).toContain('Systems that grow from the way you work')
  })
})
