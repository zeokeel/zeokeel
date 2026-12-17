import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { AnswerBubble } from './AnswerBubble.tsx'

// 移动端助理回答按受限 Markdown 渲染（第 21.3.7 节，ADR-267）
describe('AnswerBubble', () => {
  it('保留 m-bubble 样式类，渲染标题、列表、代码块、表格与链接', async () => {
    const html = await renderHtml(
      <AnswerBubble
        text={
          '## 结论\n\n- **华东** 3 条\n- 见 [商机](/a/crm/objects/opportunity)\n\n```\nls\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |'
        }
      />,
    )
    expect(html).toMatch(/class="m-bubble"[^>]*>.*data-zk="markdown"/s)
    expect(html).toMatch(/<h3[^>]*>结论<\/h3>/)
    expect(html).toContain('<strong>华东</strong>')
    // 站内链接 href 带 /m 前缀，"新标签页打开" 也留在移动端（ADR-290）
    expect(html).toMatch(/<a[^>]*href="\/m\/a\/crm\/objects\/opportunity"/)
    expect(html).toContain('data-zk="md-code"')
    expect(html).toContain('data-zk="answer-table"')
  })

  it('HTML 按文字显示', async () => {
    const html = await renderHtml(<AnswerBubble text={'<img src=x onerror=alert(1)>'} />)
    expect(html).not.toContain('<img')
    expect(html).toContain('&lt;img')
  })
})
