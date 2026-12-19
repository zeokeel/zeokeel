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

  it('液态玻璃场景：光斑只作装饰（aria-hidden），表单放在 GlassSurface 玻璃卡片里（边缘透镜由玻璃运行时生成）', async () => {
    const html = await render('zh-CN')
    const scene = html.indexOf('data-region="login-scene"')
    expect(scene).toBeGreaterThan(-1)
    expect(scene).toBeLessThan(html.indexOf('data-region="login-hero"'))
    expect(html.match(/class="zk-auth-blob[^"]*"/g)).toHaveLength(4)
    // 不再用分形噪声滤镜：透镜是按卡片尺寸生成的边缘位移图（@zeokeel/ui 的 glassRuntime）
    expect(html).not.toContain('feTurbulence')
    expect(html).toMatch(
      /<section[^>]*class="zk-glass zk-glass-condense zk-auth-card"[^>]*data-glass-size="overlay"[^>]*data-glass-lens="\d+,\d+"/,
    )
    const card = html.indexOf('zk-auth-card"')
    expect(card).toBeGreaterThan(html.indexOf('data-region="login-panel"'))
    expect(html.indexOf('data-testid="login-form"')).toBeGreaterThan(card)
    // 场景颜色由 authScene 以 CSS 变量给出
    expect(html).toContain('--zk-auth-base-from')
    // 登录页固定浅色，不跟随明暗（第 12.10.1 节）
    expect(html).toContain('data-scheme="light"')
  })

  it('恰好一个 main；卡片与品牌区的装饰都不可聚焦', async () => {
    const html = await render('zh-CN')
    expect(html.match(/<main\b/g)).toHaveLength(1)
    expect(html).not.toMatch(/tabindex="\d/)
  })

  it('卡片带状态与抖动标记（提交中 / 成功离场 / 失败抖动）', async () => {
    const i18n = await createConsoleI18n('zh-CN')
    const html = renderToString(
      <I18nextProvider i18n={i18n}>
        <LoginLayout state="busy" shake={2}>
          <form />
        </LoginLayout>
      </I18nextProvider>,
    )
    expect(html).toMatch(/class="[^"]*zk-auth-card"[^>]*aria-busy="true"[^>]*data-state="busy"/)
    expect(html).toContain('data-shake="2"')
    expect(html).toContain('class="zk-auth-progress"')
  })
})
