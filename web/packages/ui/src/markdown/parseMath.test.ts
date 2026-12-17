import { describe, expect, it } from 'vitest'
import { markdownPlainText, parseInline, parseMarkdown } from './parse.ts'

// 数学公式（ADR-334）：$$…$$ / \[…\] 块公式，$…$ / \(…\) 行内公式；避免误伤金额。
describe('数学公式解析', () => {
  it('多行 $$ 块', () => {
    expect(parseMarkdown('前文\n\n$$\na^2 + b^2 = c^2\n$$\n\n后文')).toEqual([
      { type: 'paragraph', c: [{ t: 'text', v: '前文' }] },
      { type: 'math', tex: 'a^2 + b^2 = c^2', closed: true },
      { type: 'paragraph', c: [{ t: 'text', v: '后文' }] },
    ])
  })
  it('单行 $$ 块与 \\[ \\] 块', () => {
    expect(parseMarkdown('$$E=mc^2$$')).toEqual([{ type: 'math', tex: 'E=mc^2', closed: true }])
    expect(parseMarkdown('\\[\n\\frac{1}{2}\n\\]')).toEqual([{ type: 'math', tex: '\\frac{1}{2}', closed: true }])
  })
  it('流式中未闭合的 $$ 记为未闭合', () => {
    expect(parseMarkdown('$$\nx + ')).toEqual([{ type: 'math', tex: 'x +', closed: false }])
  })
  it('段落中间的 $$ 能打断段落', () => {
    const b = parseMarkdown('如下：\n$$\nx\n$$')
    expect(b.map((x) => x.type)).toEqual(['paragraph', 'math'])
  })
  it('行内 $…$ 与 \\(…\\)', () => {
    expect(parseInline('面积 $\\pi r^2$ 平方米')).toEqual([
      { t: 'text', v: '面积 ' },
      { t: 'math', v: '\\pi r^2' },
      { t: 'text', v: ' 平方米' },
    ])
    expect(parseInline('\\(x_1\\) 与 y')).toEqual([
      { t: 'math', v: 'x_1' },
      { t: 'text', v: ' 与 y' },
    ])
  })
  it('金额与贴空格的 $ 不当作公式', () => {
    expect(parseInline('花了 $5 和 $10')).toEqual([{ t: 'text', v: '花了 $5 和 $10' }])
    expect(parseInline('a $ b $ c')).toEqual([{ t: 'text', v: 'a $ b $ c' }])
    expect(parseInline('价格 $5$10')).toEqual([{ t: 'text', v: '价格 $5$10' }])
    expect(parseInline('转义 \\$x\\$')).toEqual([{ t: 'text', v: '转义 $x$' }])
  })
  it('行内代码里的 $ 不解析', () => {
    expect(parseInline('`$x$`')).toEqual([{ t: 'code', v: '$x$' }])
  })
  it('纯文本保留公式源码', () => {
    expect(markdownPlainText('$$\nx^2\n$$\n值 $y$')).toBe('x^2\n值 y')
  })
})
