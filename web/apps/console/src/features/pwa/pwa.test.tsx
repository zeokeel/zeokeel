import { pwaState, resetPwa, setPwa } from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { installMenuItems, PWA_INSTALL_KEY } from './menu.tsx'
import { PwaLayerView } from './PwaLayer.tsx'

const t = (k: string) => `T(${k})`

describe('个人菜单里的 "安装到桌面"（第 12.14 节，ADR-433）', () => {
  it('浏览器不支持安装（或已安装）时不出现', () => {
    expect(installMenuItems(null, t)).toEqual([])
  })
  it('能直接安装：安装到桌面；iPhone / iPad：添加到主屏幕；Mac Safari：仍为安装到桌面', () => {
    expect(installMenuItems('prompt', t).map((i) => [i.key, i.label])).toEqual([[PWA_INSTALL_KEY, 'T(pwa.install)']])
    expect(installMenuItems('ios', t)[0]?.label).toBe('T(pwa.installMobile)')
    expect(installMenuItems('mac', t)[0]?.label).toBe('T(pwa.install)')
  })
})

describe('PwaLayerView：新版本提示与手工安装步骤', () => {
  it('有新版本：右下角提示卡片 "有新版本 · 刷新"', async () => {
    resetPwa()
    setPwa({ update: true })
    const html = await renderHtml(<PwaLayerView state={pwaState()} />)
    expect(html).toContain('data-zk="pwa-update"')
    expect(html).toContain('有新版本')
    expect(html).not.toContain('添加到主屏幕')
  })
})
