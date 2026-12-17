import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { Markdown } from './Markdown.tsx'
import { escapeMermaidLabels, renderMath } from './rich.ts'

let i18n: Awaited<ReturnType<typeof createI18n>>
beforeAll(async () => {
  i18n = await createI18n('zh-CN')
})
const html = (node: ReactNode) => renderToString(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>)

// 富 Markdown（ADR-334，修 r6 前端走查 P11）
describe('Markdown 排版', () => {
  it('h1/h2/h3 字号拉开层级', () => {
    const h = html(<Markdown text={'# 一\n## 二\n### 三'} />)
    expect(h).toMatch(/<h2[^>]*font-size:1.375em[^>]*>一/)
    expect(h).toMatch(/<h3[^>]*font-size:1.25em[^>]*>二/)
    expect(h).toMatch(/<h4[^>]*font-size:1.125em[^>]*>三/)
  })
  it('表格占满宽度、表头无底色、只保留横线', () => {
    const h = html(<Markdown text={'| 水果 | 价格 |\n|---|--:|\n| 苹果 | 5 |'} />)
    expect(h).toMatch(/<table[^>]*width:100%/)
    const th = /<th[^>]*>/.exec(h)?.[0] ?? ''
    expect(th).not.toContain('background')
    expect(th).not.toContain('border-left')
    expect(h).toContain('data-zk="md-table-row"')
  })
  it('有序列表留出序号空间', () => {
    const h = html(<Markdown text={'1. a\n2. b'} />)
    expect(h).toMatch(/<ol[^>]*padding-inline-start:2em/)
  })
})

describe('代码块', () => {
  it('语言名、复制图标、分隔线与高亮', () => {
    const h = html(<Markdown text={'```python\ndef f():\n    return 1\n```'} />)
    expect(h).toContain('data-zk="md-code-lang">python<')
    expect(h).toContain('aria-label="复制代码"')
    expect(h).toContain('data-tok="kw"')
    expect(h).toMatch(/data-zk="md-code-head"[^>]*border-bottom/)
  })
  it('没有语言时显示"代码"、不着色', () => {
    const h = html(<Markdown text={'```\nplain\n```'} />)
    expect(h).toContain('data-zk="md-code-lang">代码<')
    expect(h).not.toContain('data-tok=')
  })
})

describe('Mermaid', () => {
  it('闭合后进入图表容器（加载前显示源码）', () => {
    const h = html(<Markdown text={'```mermaid\ngraph TD\nA-->B\n```'} />)
    expect(h).toContain('data-zk="md-mermaid"')
    expect(h).toContain('A--&gt;B')
  })
  it('流式中未闭合时仍按代码块显示', () => {
    const h = html(<Markdown text={'```mermaid\ngraph TD\nA-->'} />)
    expect(h).not.toContain('data-zk="md-mermaid"')
    expect(h).toContain('data-zk="md-code"')
  })
})

describe('数学公式', () => {
  it('行内与块公式（加载前显示源码）', () => {
    const h = html(<Markdown text={'面积 $\\pi r^2$\n\n$$\nE=mc^2\n$$'} />)
    expect(h).toContain('data-zk="md-math"')
    expect(h).toContain('\\pi r^2')
    expect(h).toContain('data-zk="md-math-block"')
    expect(h).toContain('E=mc^2')
  })
  it('未闭合的块公式按文字显示', () => {
    const h = html(<Markdown text={'$$\nE=mc'} />)
    expect(h).not.toContain('data-zk="md-math-block"')
    expect(h).toContain('$$')
  })
  it('renderMath 输出 MathML，禁用危险命令', async () => {
    const m = await renderMath('\\frac{a}{b}', false)
    expect(m).toContain('<math')
    expect(m).not.toContain('<script')
    const bad = await renderMath('\\href{javascript:alert(1)}{x}', false)
    expect(bad).not.toMatch(/href=|<a /)
    const broken = await renderMath('\\frac{', true)
    expect(typeof broken).toBe('string')
  })
})

describe('escapeMermaidLabels：流程图标签里的 ">" 不丢（Mermaid 纯文本标签会吞掉裸 ">"）', () => {
  it('节点标签、引号与连线文字里的 ">" 转为 #gt;', () => {
    expect(escapeMermaidLabels('flowchart LR\n  A[员工提交] --> B{金额 > 5000?}')).toBe(
      'flowchart LR\n  A[员工提交] --> B{金额 #gt; 5000?}',
    )
    expect(escapeMermaidLabels('graph TD\n  A -->|超过 > 3 天| B("x > y")')).toBe(
      'graph TD\n  A -->|超过 #gt; 3 天| B("x #gt; y")',
    )
  })
  it('箭头、非对称节点形状与其他图类型保持不变', () => {
    const src = 'flowchart LR\n  A>旗形] ==> B -.-> C --o D'
    expect(escapeMermaidLabels(src)).toBe(src)
    const seq = 'sequenceDiagram\n  A->>B: x > y'
    expect(escapeMermaidLabels(seq)).toBe(seq)
  })
})
