import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { FileToolDetail, FileToolTitle } from './FileToolDetail.tsx'
import type { ChatEntry } from './personalAssistant.ts'

const tool = (over: Partial<ChatEntry>): ChatEntry => ({
  id: 'tool:t1:c1',
  kind: 'tool',
  taskId: 't1',
  callId: 'c1',
  ...over,
})
const title = (e: ChatEntry) => renderHtml(<FileToolTitle entry={e} fallback="x" />)

describe('对话中的文件步骤（ADR-314）', () => {
  it('读取：带行号范围与总行数；读完整个文件只写总行数', async () => {
    expect(
      await title(
        tool({
          title: '读取 源码.yaml',
          file: { op: 'read', name: '固定资产源码.yaml', kind: 'text', startLine: 1, endLine: 2000, totalLines: 5120 },
        }),
      ),
    ).toContain('读取 固定资产源码.yaml（第 1–2000 行，共 5120 行）')
    expect(
      await title(tool({ file: { op: 'read', name: 'a.md', startLine: 1, endLine: 30, totalLines: 30 } })),
    ).toContain('读取 a.md（共 30 行）')
    expect(
      await title(tool({ file: { op: 'read', name: '合同.pdf', kind: 'pdf', pages: '1-5', totalPages: 12 } })),
    ).toContain('读取 合同.pdf（第 1–5 页，共 12 页）')
    expect(
      await title(
        tool({
          file: {
            op: 'read',
            name: '资产.xlsx',
            kind: 'workbook',
            sheet: '清单',
            startLine: 1,
            endLine: 40,
            totalRows: 40,
          },
        }),
      ),
    ).toContain('读取 资产.xlsx · 清单（第 1–40 行数据，共 40 行）')
  })

  it('搜索：标题带处数，展开列出命中文件', async () => {
    const e = tool({
      file: { op: 'search', query: '合同编号', count: 12, files: [{ path: 'uploads/a.yaml', count: 10, line: 3 }] },
    })
    expect(await title(e)).toMatch(/在工作区搜索 (&#39;|&#x27;|')合同编号\1（12 处）/)
    const html = await renderHtml(<FileToolDetail entry={e} />)
    expect(html).toContain('查看命中的文件（1）')
    expect(html).toContain('uploads/a.yaml')
    expect(html).toContain('10 处')
  })

  it('修改：标题带增删行数，展开差异且不显示内部文件头', async () => {
    const e = tool({
      title: '修改 报告.md',
      file: {
        op: 'edit',
        name: '报告.md',
        added: 3,
        removed: 1,
        diff: '--- a/reports/报告.md\n+++ b/reports/报告.md\n@@ 第 1 行起 @@\n-旧内容\n+新内容',
      },
    })
    expect(await title(e)).toContain('修改了 报告.md（+3 / −1 行）')
    const html = await renderHtml(<FileToolDetail entry={e} />)
    expect(html).toContain('查看改动')
    expect(html).toContain('+新内容')
    expect(html).toContain('-旧内容')
    expect(html).not.toContain('reports/报告.md')
    expect(await title(tool({ file: { op: 'write', name: '周报.md', added: 5, created: true } }))).toContain(
      '新建了 周报.md（5 行）',
    )
  })

  it('失败或无摘要：标题原样，无详情', async () => {
    expect(await title(tool({ title: '读取 a.md', file: { op: 'read', name: 'a.md', error: true } }))).toContain(
      '读取 a.md',
    )
    expect(await renderHtml(<FileToolDetail entry={tool({ title: '查询客户' })} />)).toBe('')
  })
})
