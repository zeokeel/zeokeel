import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { BrandingPreview } from './AppearancePage.tsx'

describe('BrandingPreview（外观实时预览）', () => {
  const nav = [
    { key: '1', label: '客户' },
    { key: '2', label: '商机' },
  ]
  it('标题、Logo（只以 <img>）、页脚与导航布局按当前设置显示', async () => {
    const logo = 'data:image/png;base64,AAAA'
    const html = await renderHtml(
      <BrandingPreview
        branding={{ title: '销售', logo, footer: '信息部维护', navLayout: 'top' }}
        fallbackTitle="CRM"
        nav={nav}
      />,
    )
    expect(html).toContain('data-nav="top"')
    expect(html).toContain('销售')
    expect(html).toContain(`src="${logo}"`)
    expect(html).toContain('信息部维护')
    expect(html).toContain('商机')
  })
  it('未设置标题时用应用名；默认左侧导航', async () => {
    const html = await renderHtml(<BrandingPreview branding={{}} fallbackTitle="CRM" nav={nav} />)
    expect(html).toContain('data-nav="sidebar"')
    expect(html).toContain('CRM')
    expect(html).not.toContain('data-zk="preview-footer"')
  })
})
