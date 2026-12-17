import { describe, expect, it } from 'vitest'
import { faviconHref } from './branding.ts'
import type { SiteBranding } from './manifest.ts'

const b: SiteBranding = {
  title: '销售',
  primaryColor: '#3358D4',
  navLayout: 'sidebar',
  home: 'auto',
  density: 'comfortable',
}

describe('faviconHref（第 12.12.1 节）', () => {
  it('有 Logo 时使用 Logo', () => {
    const logo = 'data:image/png;base64,AAAA'
    expect(faviconHref({ ...b, logo }, '销售')).toBe(logo)
  })
  it('无 Logo 时生成主色底的 SVG 图标块（取标题首字，转义）', () => {
    const href = faviconHref({ ...b, primaryColor: '#1A7F4B' }, '<销售>')
    expect(href.startsWith('data:image/svg+xml,')).toBe(true)
    const svg = decodeURIComponent(href.slice('data:image/svg+xml,'.length))
    expect(svg).toContain('#1A7F4B')
    expect(svg).toContain('&lt;')
    expect(svg).not.toContain('<销')
  })
  it('非法主色退回设计系统主色', () => {
    const svg = decodeURIComponent(faviconHref({ ...b, primaryColor: 'red"/><script>' }, 'x'))
    expect(svg).not.toContain('script')
  })
})
