import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { DslDiffEditor } from './DslDiffEditor.tsx'

describe('DslDiffEditor', () => {
  it('服务端渲染只输出容器（Monaco 在浏览器中按需加载）', () => {
    const html = renderToString(<DslDiffEditor before="a: 1" after="a: 2" height={200} />)
    expect(html).toContain('data-testid="dsl-diff-editor"')
    expect(html).toContain('height:200px')
  })
})
