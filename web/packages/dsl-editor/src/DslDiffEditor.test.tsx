import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { DslDiffEditor, monacoTheme } from './DslDiffEditor.tsx'

describe('DslDiffEditor', () => {
  it('服务端渲染只输出容器（Monaco 在浏览器中按需加载）', () => {
    const html = renderToString(<DslDiffEditor before="a: 1" after="a: 2" height={200} />)
    expect(html).toContain('data-testid="dsl-diff-editor"')
    expect(html).toContain('height:200px')
  })

  it('深色模式用 Monaco 的 vs-dark 主题（走查：深色下差异仍是浅色）', () => {
    expect(monacoTheme('dark')).toBe('vs-dark')
    expect(monacoTheme('light')).toBe('vs')
    expect(monacoTheme(undefined)).toBe('vs')
    const html = renderToString(<DslDiffEditor before="a" after="b" theme="dark" />)
    expect(html).toContain('data-theme="dark"')
  })
})
