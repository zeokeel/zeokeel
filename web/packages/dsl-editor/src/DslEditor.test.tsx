import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { DslEditor } from './DslEditor.tsx'

describe('DslEditor', () => {
  it('revealLine：要定位的行（编辑器加载后滚动到该行并选中）', () => {
    const html = renderToString(
      <DslEditor value="a: 1\n" onChange={() => {}} kindSchemas={{}} path="x.yaml" revealLine={7} />,
    )
    expect(html).toContain('data-reveal-line="7"')
  })

  it('theme：深色模式容器标记为 dark（Monaco 用 vs-dark）', () => {
    const html = renderToString(<DslEditor value="" onChange={() => {}} kindSchemas={{}} path="x.yaml" theme="dark" />)
    expect(html).toContain('data-theme="dark"')
  })
})
