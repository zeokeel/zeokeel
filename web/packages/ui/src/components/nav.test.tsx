import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { ZkLink, ZkNavigationProvider } from './nav.tsx'

// 站内链接的 href 前缀（ADR-290）：移动端传 basename=/m，新标签页打开也留在移动端
describe('ZkNavigationProvider basename', () => {
  it('不传 basename 时 href 不变', () => {
    const s = renderToString(
      <ZkNavigationProvider navigate={() => {}}>
        <ZkLink to="/a/crm">CRM</ZkLink>
      </ZkNavigationProvider>,
    )
    expect(s).toContain('href="/a/crm"')
  })

  it('传 basename 时站内绝对路径加前缀', () => {
    const s = renderToString(
      <ZkNavigationProvider navigate={() => {}} basename="/m">
        <ZkLink to="/a/crm">CRM</ZkLink>
        <ZkLink to="relative">R</ZkLink>
      </ZkNavigationProvider>,
    )
    expect(s).toContain('href="/m/a/crm"')
    expect(s).toContain('href="relative"')
  })
})
