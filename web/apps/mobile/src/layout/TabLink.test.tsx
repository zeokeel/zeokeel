import { renderToString } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { describe, expect, it } from 'vitest'
import { TabLink } from './TabLink.tsx'

describe('TabLink（底部标签是真实链接，可在新标签页打开）', () => {
  it('href 带路由 basename（/m）', () => {
    const html = renderToString(
      <MemoryRouter basename="/m" initialEntries={['/m/']}>
        <TabLink to="/a/crm/objects/deal">商机</TabLink>
      </MemoryRouter>,
    )
    expect(html).toContain('href="/m/a/crm/objects/deal"')
    expect(html).toContain('>商机</a>')
  })
})
