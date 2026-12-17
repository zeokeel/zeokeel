import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { DesktopOnlyView } from './DesktopOnlyView.tsx'

describe('DesktopOnlyView（仪表盘直达链接不再是死路）', () => {
  it('说明原因，提供 "打开桌面版"（真实链接）、复制链接与回到应用首页', async () => {
    const html = await renderHtml(<DesktopOnlyView name="资产价值" href="/a/am/views/asset_stats" home="/a/am" />)
    expect(html).toContain('「资产价值」请在电脑上查看')
    // 带 desktop=1：手机上打开时后端不再转回移动端（第 12.12.5 节）
    expect(html).toMatch(/<a[^>]+href="\/a\/am\/views\/asset_stats\?desktop=1"[^>]*>[^<]*打开桌面版/)
    expect(html).toContain('复制链接')
    expect(html).toContain('回到应用首页')
  })
})
