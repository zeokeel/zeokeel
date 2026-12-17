import { Button } from 'antd'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ZkBrandScope, ZkThemeProvider } from './ThemeProvider.tsx'

describe('ZkThemeProvider', () => {
  it('注入 CSS 变量与全局样式', () => {
    const html = renderToString(
      <ZkThemeProvider>
        <Button type="primary">提交</Button>
      </ZkThemeProvider>,
    )
    expect(html).toContain('--zk-color-primary:#3358D4;')
    expect(html).toContain('::selection')
    expect(html).toContain('提交')
  })
  it('branding 覆盖主色变量', () => {
    const html = renderToString(
      <ZkThemeProvider branding={{ primaryColor: '#0F766E' }}>
        <span />
      </ZkThemeProvider>,
    )
    expect(html).toContain('--zk-color-primary:#0F766E;')
  })
  it('ZkBrandScope 只在子树上覆盖主色', () => {
    const html = renderToString(
      <ZkBrandScope branding={{ primaryColor: '#0F766E' }}>
        <span>预览</span>
      </ZkBrandScope>,
    )
    expect(html).toMatch(/--zk-color-primary:\s*#0F766E/)
  })
})
