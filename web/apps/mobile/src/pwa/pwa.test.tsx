import { pwaState, resetPwa, setPwa } from '@zeokeel/ui'
import { List } from 'antd-mobile'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { InstallItem } from './InstallItem.tsx'
import { createMobileI18n } from './i18n.ts'
import { PwaLayerView } from './PwaLayer.tsx'

// 移动端可安装应用（第 12.14 节，ADR-433）："我的 · 通用" 里的 "添加到主屏幕"，新版本提示在顶部。
describe('InstallItem', () => {
  it('浏览器不支持安装或已安装：不出现', async () => {
    expect(await renderHtml(<List>{<InstallItem mode={null} />}</List>)).not.toContain('添加到主屏幕')
  })
  it('可以安装（Android 直接安装、iPhone 手工步骤）：添加到主屏幕', async () => {
    for (const mode of ['prompt', 'ios'] as const) {
      const html = await renderHtml(
        <List>
          <InstallItem mode={mode} />
        </List>,
      )
      expect(html).toContain('data-action="pwa-install"')
      expect(html).toContain('添加到主屏幕')
    }
  })
})

describe('PwaLayerView', () => {
  it('有新版本：顶部提示（让出刘海与底部标签栏）', async () => {
    resetPwa()
    setPwa({ update: true })
    const html = await renderHtml(<PwaLayerView state={pwaState()} />)
    expect(html).toContain('data-zk="pwa-update"')
    expect(html).toContain('safe-area-inset-top')
  })
})

describe('createMobileI18n', () => {
  it('在通用文案之外加入可安装应用的文案（中英文）', async () => {
    const zh = await createMobileI18n('zh-CN')
    expect(zh.t('pwa.update.title')).toBe('有新版本')
    expect(zh.t('mobileMe.general')).toBe('通用')
    const en = await createMobileI18n('en-US')
    expect(en.t('pwa.installMobile')).toBe('Add to Home Screen')
  })
})
