import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { LinkButton } from './LinkButton.tsx'
import { ZkNavigationProvider } from './nav.tsx'

describe('LinkButton（按钮样式的站内链接）', () => {
  it('渲染为一个带 href 的按钮样式 <a>，不是 <a> 里再套 <button>', () => {
    const s = renderToString(
      <ZkNavigationProvider navigate={() => {}}>
        <LinkButton to="/new" type="primary" data-action="new-app">
          新建应用
        </LinkButton>
      </ZkNavigationProvider>,
    )
    expect(s).toMatch(/<a[^>]*href="\/new"/)
    expect(s).toContain('ant-btn-primary')
    expect(s).toContain('data-action="new-app"')
    expect(s).not.toContain('<button')
  })

  it('挂在子路径下时 href 带前缀', () => {
    const s = renderToString(
      <ZkNavigationProvider navigate={() => {}} basename="/m">
        <LinkButton to="/todo">待办</LinkButton>
      </ZkNavigationProvider>,
    )
    expect(s).toMatch(/href="\/m\/todo"/)
  })
})
