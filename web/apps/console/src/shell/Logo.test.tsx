import { renderToString } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { describe, expect, it } from 'vitest'
import { Logo } from './Logo.tsx'

describe('侧栏品牌 Logo（品牌目录派生）', () => {
  it('使用品牌目录派生的透明标记，名称单独渲染', () => {
    const html = renderToString(
      <MemoryRouter>
        <Logo name="ZeoKeel" />
      </MemoryRouter>,
    )
    expect(html).toContain('src="/logo-mark.svg"')
    expect(html).toContain('width="28"')
    expect(html).toContain('height="28"')
    expect(html).toContain('ZeoKeel')
    // 不再内联旧的手绘 28×28 标志
    expect(html).not.toContain('viewBox="0 0 28 28"')
  })
})
