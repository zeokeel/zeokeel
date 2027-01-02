import type { FilePreview } from '@zeokeel/api-client'
import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { FILE_PREVIEW_CSS, FilePreviewBody, UnifiedDiffView } from './FilePreviewBody.tsx'

let i18n: Awaited<ReturnType<typeof createI18n>>
beforeAll(async () => {
  i18n = await createI18n('zh-CN')
})

function stripStyleBlocks(html: string): string {
  let out = ''
  let i = 0
  while (i < html.length) {
    const start = html.indexOf('<style', i)
    if (start < 0) {
      out += html.slice(i)
      break
    }
    out += html.slice(i, start)
    const openEnd = html.indexOf('>', start)
    const close = openEnd < 0 ? -1 : html.indexOf('</style>', openEnd + 1)
    if (openEnd < 0 || close < 0) {
      out += html.slice(start)
      break
    }
    i = close + '</style>'.length
  }
  return out
}

function html(node: ReactNode): string {
  return stripStyleBlocks(renderToString(<I18nextProvider i18n={i18n}>{node}</I18nextProvider>))
}

const base = { path: 'r/a', name: 'a', bytes: 10, mime: 'x', modifiedAt: '2026-12-16T00:00:00Z' }
const pv = (p: Partial<FilePreview>): FilePreview => ({ ...base, kind: 'text', ...p }) as FilePreview

describe('FilePreviewBody', () => {
  it('Word 代码块（B12，ADR-370）：pre 保留空白、等宽字体、可横向滚动，深色模式走 CSS 变量', () => {
    const pre = /\.zk-fp-doc pre\{([^}]*)\}/.exec(FILE_PREVIEW_CSS)?.[1] ?? ''
    expect(pre).toContain('white-space:pre')
    expect(pre).toContain('overflow-x:auto')
    expect(pre).toContain('var(')
    expect(FILE_PREVIEW_CSS).toMatch(/\.zk-fp-doc pre,\.zk-fp-doc code\{[^}]*font-family:[^}]*monospace/)
    expect(FILE_PREVIEW_CSS).toMatch(/\.zk-fp-doc pre\{[^}]*overflow-wrap:normal/)
  })
  it('Word：渲染服务端 HTML 与说明', () => {
    const h = html(<FilePreviewBody preview={pv({ kind: 'html', html: '<h1>采购制度</h1><p>正文</p>' })} />)
    expect(h).toContain('data-zk="file-preview-doc"')
    expect(h).toContain('<h1>采购制度</h1>')
    expect(h).toContain('只显示文字、表格与图片')
  })
  it('表格：工作表标签、列字母、行号与分页', () => {
    const h = html(
      <FilePreviewBody
        preview={pv({
          kind: 'table',
          table: {
            sheets: ['明细', '汇总'],
            sheet: '汇总',
            rows: [
              ['编号', '名称'],
              ['1', '笔记本'],
            ],
            offset: 200,
            totalRows: 451,
            columns: 70,
            clipped: true,
          },
        })}
        onSheet={() => {}}
        onOffset={() => {}}
      />,
    )
    expect(h).toContain('data-sheet="汇总"')
    expect(h).toMatch(/data-sheet="汇总"[^>]*aria-pressed="true"|aria-pressed="true"[^>]*data-sheet="汇总"/)
    expect(h).toContain('>A<')
    expect(h).toContain('>B<')
    expect(h).toContain('>201<')
    expect(h).toContain('笔记本')
    expect(h).toContain('第 201–202 行，共 451 行')
    expect(h).toContain('共 70 列，这里只显示前 60 列')
    expect(h).toContain('data-action="file-preview-prev"')
  })
  it('CSV 没有工作表时不显示标签', () => {
    const h = html(
      <FilePreviewBody
        preview={pv({ kind: 'table', table: { sheets: [], rows: [['a']], offset: 0, totalRows: 1, columns: 1 } })}
      />,
    )
    expect(h).not.toContain('data-sheet=')
  })
  it('幻灯片：逐页标题、文字与图片', () => {
    const h = html(
      <FilePreviewBody
        preview={pv({
          kind: 'slides',
          slides: [
            { index: 1, title: '年度目标', texts: ['收入增长'], images: ['data:image/png;base64,AAAA'] },
            { index: 2, texts: [], images: [] },
          ],
        })}
      />,
    )
    expect(h).toContain('第 1 页')
    expect(h).toContain('年度目标')
    expect(h).toContain('src="data:image/png;base64,AAAA"')
    expect(h).toContain('这一页没有文字')
  })
  it('文本：行号与截断提示', () => {
    const h = html(<FilePreviewBody preview={pv({ kind: 'text', text: 'a\nb\n', lines: 2, truncated: true })} />)
    expect(h).toContain('data-zk="file-preview-code"')
    expect(h).toContain('1\n2</pre>')
    expect(h).toContain('文件较长')
  })
  it('Markdown 渲染', () => {
    const h = html(<FilePreviewBody preview={pv({ kind: 'markdown', text: '# 周报' })} />)
    expect(h).toContain('周报')
    expect(h).toContain('data-zk="file-preview-markdown"')
  })
  it('PDF 与图片用地址显示', () => {
    expect(html(<FilePreviewBody preview={pv({ kind: 'pdf', url: '/agent/files/t' })} />)).toContain(
      'src="/agent/files/t"',
    )
    expect(html(<FilePreviewBody preview={pv({ kind: 'image', url: '/agent/files/i' })} />)).toContain('<img')
  })
  it('过大、不支持、损坏给出说明与下载入口', () => {
    const dl = <button type="button">下载</button>
    let h = html(<FilePreviewBody preview={pv({ kind: 'too_large', limitBytes: 20 << 20 })} fallbackAction={dl} />)
    expect(h).toContain('文件较大（超过 20 MB）')
    expect(h).toContain('下载')
    h = html(<FilePreviewBody preview={pv({ kind: 'unsupported', reason: '文件已损坏' })} fallbackAction={dl} />)
    expect(h).toContain('无法预览：文件已损坏')
    h = html(<FilePreviewBody preview={pv({ kind: 'unsupported' })} />)
    expect(h).toContain('暂不支持在线预览')
  })
})

describe('UnifiedDiffView', () => {
  it('去掉文件头，增删行着色', () => {
    const h = html(<UnifiedDiffView diff={'--- a/x\n+++ b/x\n@@ -1 +1 @@\n-旧\n+新\n 同'} />)
    expect(h).not.toContain('+++ b/x')
    expect(h).toContain('data-line="add"')
    expect(h).toContain('data-line="del"')
    expect(h).toContain('新')
  })
})
