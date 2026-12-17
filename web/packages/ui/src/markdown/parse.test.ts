import { describe, expect, it } from 'vitest'
import {
  type Block,
  type Inline,
  isTableSeparator,
  markdownPlainText,
  parseInline,
  parseMarkdown,
  safeHref,
  tableCells,
} from './parse.ts'

const text = (v: string): Inline => ({ t: 'text', v })
const perfIt =
  (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env?.ZEOKEEL_PERF === '1'
    ? it
    : it.skip

describe('safeHref（链接协议白名单，ADR-267）', () => {
  it('只接受 http / https / mailto 与站内相对路径', () => {
    expect(safeHref('https://example.com/a?b=1')).toEqual({ kind: 'external', href: 'https://example.com/a?b=1' })
    expect(safeHref('HTTP://example.com')).toEqual({ kind: 'external', href: 'HTTP://example.com' })
    expect(safeHref('mailto:a@b.cn')).toEqual({ kind: 'mailto', href: 'mailto:a@b.cn' })
    expect(safeHref('/a/crm/objects/customer')).toEqual({ kind: 'internal', href: '/a/crm/objects/customer' })
  })

  it('拒绝 javascript: / data: / vbscript: / 协议相对地址 / 反斜杠与控制字符', () => {
    for (const bad of [
      'javascript:alert(1)',
      ' JavaScript:alert(1)',
      'java\nscript:alert(1)',
      'data:text/html,<script>alert(1)</script>',
      'vbscript:x',
      '//evil.com/x',
      '/\\evil.com',
      'file:///etc/passwd',
      'ftp://x.cn',
      'relative/path',
      '#top',
      '',
    ])
      expect(safeHref(bad), bad).toBeNull()
  })
})

describe('parseInline', () => {
  it('粗体、斜体、删除线、行内代码可嵌套', () => {
    expect(parseInline('a **粗 *斜* 体** ~~删~~ `x*y*`')).toEqual([
      text('a '),
      { t: 'strong', c: [text('粗 '), { t: 'em', c: [text('斜')] }, text(' 体')] },
      text(' '),
      { t: 'del', c: [text('删')] },
      text(' '),
      { t: 'code', v: 'x*y*' },
    ])
  })

  it('未闭合的粗体 / 代码按原文显示（流式输出中途）', () => {
    expect(parseInline('正在 **生成')).toEqual([text('正在 **生成')])
    expect(parseInline('看 `代码')).toEqual([text('看 `代码')])
  })

  it('下划线在词中不算强调（snake_case）', () => {
    expect(parseInline('字段 order_line_item 与 _斜_')).toEqual([
      text('字段 order_line_item 与 '),
      { t: 'em', c: [text('斜')] },
    ])
  })

  it('反斜杠转义', () => {
    expect(parseInline('\\*不是斜体\\*')).toEqual([text('*不是斜体*')])
  })

  it('链接：安全协议渲染为链接，其他协议只显示文字', () => {
    expect(parseInline('[文档](https://x.cn/d) [记录](/a/crm/r/1) [坏](javascript:alert(1))')).toEqual([
      { t: 'link', kind: 'external', href: 'https://x.cn/d', c: [text('文档')] },
      text(' '),
      { t: 'link', kind: 'internal', href: '/a/crm/r/1', c: [text('记录')] },
      text(' '),
      text('坏'),
    ])
  })

  it('自动识别裸 URL 与尖括号链接，去掉句末标点', () => {
    expect(parseInline('见 https://x.cn/a_b?q=1。然后 <https://y.cn>')).toEqual([
      text('见 '),
      { t: 'link', kind: 'external', href: 'https://x.cn/a_b?q=1', c: [text('https://x.cn/a_b?q=1')] },
      text('。然后 '),
      { t: 'link', kind: 'external', href: 'https://y.cn', c: [text('https://y.cn')] },
    ])
  })

  it('图片不加载，显示为链接', () => {
    expect(parseInline('![架构图](https://x.cn/a.png) ![x](javascript:1)')).toEqual([
      { t: 'image', alt: '架构图', kind: 'external', href: 'https://x.cn/a.png' },
      text(' '),
      { t: 'image', alt: 'x' },
    ])
  })

  it('HTML 标签按文字保留', () => {
    expect(parseInline('<img src=x onerror=alert(1)> <script>alert(1)</script>')).toEqual([
      text('<img src=x onerror=alert(1)> <script>alert(1)</script>'),
    ])
  })
})

describe('parseMarkdown 块级语法', () => {
  it('标题、段落（保留软换行）、分割线', () => {
    expect(parseMarkdown('# 一\n## 二 ##\n第一行\n第二行\n\n---\n#不是标题')).toEqual<Block[]>([
      { type: 'heading', level: 1, c: [text('一')] },
      { type: 'heading', level: 2, c: [text('二')] },
      { type: 'paragraph', c: [text('第一行\n第二行')] },
      { type: 'hr' },
      { type: 'paragraph', c: [text('#不是标题')] },
    ])
  })

  it('围栏代码块保留原文；未闭合时也是代码块（流式）', () => {
    expect(parseMarkdown('```sql\nselect *\n  from t\n```\n后文')).toEqual<Block[]>([
      { type: 'code', lang: 'sql', text: 'select *\n  from t', closed: true },
      { type: 'paragraph', c: [text('后文')] },
    ])
    expect(parseMarkdown('前文\n~~~\n**不解析**')).toEqual<Block[]>([
      { type: 'paragraph', c: [text('前文')] },
      { type: 'code', lang: '', text: '**不解析**', closed: false },
    ])
  })

  it('无序 / 有序列表、嵌套与任务列表', () => {
    const md = ['- 甲', '  - 甲一', '- [x] 已办', '- [ ] 待办', '', '3. 三', '4. 四'].join('\n')
    expect(parseMarkdown(md)).toEqual<Block[]>([
      {
        type: 'list',
        ordered: false,
        start: 1,
        items: [
          {
            blocks: [
              { type: 'paragraph', c: [text('甲')] },
              {
                type: 'list',
                ordered: false,
                start: 1,
                items: [{ blocks: [{ type: 'paragraph', c: [text('甲一')] }] }],
              },
            ],
          },
          { task: true, blocks: [{ type: 'paragraph', c: [text('已办')] }] },
          { task: false, blocks: [{ type: 'paragraph', c: [text('待办')] }] },
        ],
      },
      {
        type: 'list',
        ordered: true,
        start: 3,
        items: [
          { blocks: [{ type: 'paragraph', c: [text('三')] }] },
          { blocks: [{ type: 'paragraph', c: [text('四')] }] },
        ],
      },
    ])
  })

  it('有序列表下两格缩进的子列表仍归入上一项', () => {
    const blocks = parseMarkdown('1. 第一步\n  - 细节\n2. 第二步')
    expect(blocks).toHaveLength(1)
    const list = blocks[0] as Extract<Block, { type: 'list' }>
    expect(list.items).toHaveLength(2)
    expect(list.items[0]?.blocks[1]?.type).toBe('list')
  })

  it('列表项中的代码块', () => {
    const blocks = parseMarkdown('- 执行：\n  ```bash\n  ls -l\n  ```\n- 完成')
    const list = blocks[0] as Extract<Block, { type: 'list' }>
    expect(list.items[0]?.blocks[1]).toEqual({ type: 'code', lang: 'bash', text: 'ls -l', closed: true })
    expect(list.items).toHaveLength(2)
  })

  it('引用可包含其他块', () => {
    expect(parseMarkdown('> 注意\n> - 一\n\n正文')).toEqual<Block[]>([
      {
        type: 'quote',
        blocks: [
          { type: 'paragraph', c: [text('注意')] },
          { type: 'list', ordered: false, start: 1, items: [{ blocks: [{ type: 'paragraph', c: [text('一')] }] }] },
        ],
      },
      { type: 'paragraph', c: [text('正文')] },
    ])
  })

  it('表格：对齐、行内语法、单元格数补齐（复用表格拆分规则）', () => {
    expect(parseMarkdown('区域 | 金额\n:--- | ---:\n**华东** | 1\n华北')).toEqual<Block[]>([
      {
        type: 'table',
        align: ['left', 'right'],
        header: [[text('区域')], [text('金额')]],
        rows: [
          [[{ t: 'strong', c: [text('华东')] }], [text('1')]],
          [[text('华北')], []],
        ],
      },
    ])
    // 分隔行列数与表头不符：不是表格
    expect(parseMarkdown('a | b\n---')[0]?.type).toBe('paragraph')
  })

  it('原始 HTML 不解析', () => {
    expect(parseMarkdown('<script>alert(1)</script>')).toEqual<Block[]>([
      { type: 'paragraph', c: [text('<script>alert(1)</script>')] },
    ])
  })

  perfIt('20KB 长回答解析（预热后）在 100ms 内：防止退化为平方复杂度', () => {
    const chunk =
      '## 小节\n\n一段**说明**文字 https://x.cn/a `code` 与 _强调_。\n\n- 一\n- 二\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n```js\nconst a = 1\n```\n\n'
    const md = chunk.repeat(Math.ceil(20000 / chunk.length))
    parseMarkdown(md) // 预热（JIT）；机器负载高时首轮偏慢
    const t0 = performance.now()
    parseMarkdown(md)
    expect(performance.now() - t0).toBeLessThan(100)
  })

  perfIt('病态输入不会超线性', () => {
    const md = `${'*'.repeat(5000)}${'['.repeat(5000)}${'`'.repeat(3000)}`
    const t0 = performance.now()
    parseMarkdown(md)
    expect(performance.now() - t0).toBeLessThan(500)
  })
})

describe('表格单元格工具（与 @zeokeel/assistant 的 splitMarkdownTables 共用）', () => {
  it('tableCells / isTableSeparator', () => {
    expect(tableCells('| a | b\\|c |')).toEqual(['a', 'b|c'])
    expect(isTableSeparator('| :--- | ---: |')).toBe(true)
    expect(isTableSeparator('普通')).toBe(false)
  })
})

describe('markdownPlainText（列表摘要等只显示纯文本的地方）', () => {
  it('去掉标记，保留文字', () => {
    expect(markdownPlainText('## 结论\n\n**3 份**合同，见 [列表](/a/crm)。\n\n- 一\n- 二\n\n```\ncode\n```')).toBe(
      '结论\n3 份合同，见 列表。\n一\n二\ncode',
    )
  })
})
