import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { MobileSuggestion, NavToggle } from './SiteNarrow.tsx'

describe('窄屏（< 768px）应用站点', () => {
  it('手机版建议是醒目的横幅：说明 + 主按钮 "打开手机版"（链接到 /m 下的同一页面）+ 继续使用电脑版', async () => {
    const html = await renderHtml(<MobileSuggestion href="/m/a/crm" onDismiss={() => {}} />)
    expect(html).toContain('data-zk="mobile-suggestion"')
    expect(html).toContain('href="/m/a/crm"')
    expect(html).toContain('打开手机版')
    expect(html).toMatch(/ant-btn-primary/)
    expect(html).toContain('继续使用电脑版')
    expect(html).toMatch(/<section[^>]*aria-labelledby="mobile-suggestion-title"/)
  })

  it('导航按钮：有可读名称，声明控制的抽屉与展开状态', async () => {
    const html = await renderHtml(<NavToggle open={false} onClick={() => {}} />)
    expect(html).toContain('aria-label="打开菜单"')
    expect(html).toContain('aria-expanded="false"')
    expect(html).toContain('aria-controls="site-nav-drawer"')
  })
})
