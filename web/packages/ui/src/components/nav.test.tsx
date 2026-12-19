import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { spaClick, ZkLink, ZkNavigationProvider } from './nav.tsx'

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

describe('spaClick 先执行调用方的 onClick', () => {
  const click = (over: Partial<Record<string, unknown>> = {}) => {
    const e = {
      defaultPrevented: false,
      button: 0,
      metaKey: false,
      ctrlKey: false,
      shiftKey: false,
      altKey: false,
      ...over,
    }
    return Object.assign(e, { preventDefault: () => Object.assign(e, { defaultPrevented: true }) })
  }

  it('普通单击：先调 onClick（如关闭抽屉），再单页导航', () => {
    const calls: string[] = []
    const e = click()
    spaClick(
      (to) => calls.push(`go ${to}`),
      '/x',
      undefined,
      () => calls.push('before'),
    )(e as never)
    expect(calls).toEqual(['before', 'go /x'])
    expect(e.defaultPrevented).toBe(true)
  })

  it('onClick 阻止默认行为时不导航', () => {
    const calls: string[] = []
    spaClick(
      (to) => calls.push(`go ${to}`),
      '/x',
      undefined,
      (ev) => ev.preventDefault(),
    )(click() as never)
    expect(calls).toEqual([])
  })
})
