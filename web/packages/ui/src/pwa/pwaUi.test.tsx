import { createI18n, I18nextProvider, pwaEnUS, pwaZhCN } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { describe, expect, it, vi } from 'vitest'
import { InstallSteps } from './InstallSteps.tsx'
import { usePwa } from './pwa.ts'
import { UpdateBanner } from './UpdateBanner.tsx'

const TEXT = {
  title: pwaZhCN.pwa.update.title,
  hint: pwaZhCN.pwa.update.hint,
  reload: pwaZhCN.pwa.update.reload,
  later: pwaZhCN.pwa.update.later,
}
const STEPS = (m: 'ios' | 'mac') =>
  [1, 2, 3].map((i) => (pwaZhCN.pwa.guide as Record<string, string>)[`${m}${i}`] ?? '')

async function render(node: ReactNode): Promise<string> {
  const i18n = await createI18n('zh-CN')
  i18n.addResourceBundle('zh-CN', 'translation', pwaZhCN, true, false)
  i18n.addResourceBundle('en-US', 'translation', pwaEnUS, true, false)
  return renderToString(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>)
}

describe('UpdateBanner：新版本提示', () => {
  it('状态提示（role=status，读屏会念出）+ "刷新" 主按钮 + "稍后"', async () => {
    const html = await render(<UpdateBanner text={TEXT} onReload={vi.fn()} onLater={vi.fn()} />)
    expect(html).toContain('role="status"')
    expect(html).toContain('data-zk="pwa-update"')
    expect(html).toContain('有新版本')
    expect(html).toContain('刷新页面即可使用')
    expect(html).toMatch(/<button[^>]*data-action="pwa-reload"[^>]*>刷新<\/button>/)
    expect(html).toMatch(/<button[^>]*data-action="pwa-later"[^>]*>稍后<\/button>/)
  })
  it('移动端放在顶部并让出刘海区域，桌面端在右下角', async () => {
    expect(await render(<UpdateBanner text={TEXT} placement="top" onReload={vi.fn()} onLater={vi.fn()} />)).toContain(
      'safe-area-inset-top',
    )
    expect(await render(<UpdateBanner text={TEXT} onReload={vi.fn()} onLater={vi.fn()} />)).toMatch(/bottom:\d+px/)
  })
})

describe('InstallSteps：浏览器没有安装接口时的手工步骤', () => {
  it('iOS：三步，第一步带分享图标', async () => {
    const html = await render(<InstallSteps mode="ios" steps={STEPS('ios')} />)
    expect(html).toContain('<ol')
    expect(html.match(/<li/g)).toHaveLength(3)
    expect(html).toContain('「分享」')
    expect(html).toContain('添加到主屏幕')
    expect(html).toContain('data-zk="ios-share-icon"')
  })
  it('Mac Safari：文件 → 添加到程序坞', async () => {
    const html = await render(<InstallSteps mode="mac" steps={STEPS('mac')} />)
    expect(html).toContain('添加到程序坞')
    expect(html).not.toContain('ios-share-icon')
  })
})

function Probe() {
  const s = usePwa()
  return <i>{JSON.stringify(s)}</i>
}

describe('usePwa', () => {
  it('服务端渲染（与测试）时为空状态，不报缺少 getServerSnapshot', () => {
    expect(renderToString(<Probe />)).toContain('&quot;install&quot;:null')
  })
})
