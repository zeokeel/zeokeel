import { describe, expect, it, vi } from 'vitest'
import {
  buildWorkspaceTree,
  canExportDocx,
  columnLabel,
  conversationFileChanges,
  exportAssistantFile,
  exportedDownload,
  type FileVersion,
  fileTypeOf,
  fileVersionSourceKey,
  filterTreeChanged,
  listAssistantFileVersions,
  previewAssistantFile,
  restoreAssistantFileVersion,
} from './assistantFilePreview.ts'
import type { AssistantFileItem } from './personalAssistant.ts'

const item = (path: string, extra: Partial<AssistantFileItem> = {}): AssistantFileItem => ({
  path,
  name: path.split('/').at(-1) ?? path,
  bytes: 1,
  mime: 'text/plain',
  modifiedAt: '2026-12-16T00:00:00Z',
  previewable: true,
  source: 'workspace',
  ...extra,
})

describe('文件预览 API', () => {
  it('预览、版本、恢复、导出调用对应能力并只传给定参数', async () => {
    const call = vi.fn().mockResolvedValue({})
    await previewAssistantFile({ call }, { path: 'a.xlsx', sheet: '汇总', offset: 200 })
    expect(call).toHaveBeenLastCalledWith(
      'platform.assistant.file.preview',
      { path: 'a.xlsx', sheet: '汇总', offset: 200 },
      {},
    )
    await previewAssistantFile({ call }, { path: 'a.md', versionId: 'v1' })
    expect(call).toHaveBeenLastCalledWith('platform.assistant.file.preview', { path: 'a.md', versionId: 'v1' }, {})
    await listAssistantFileVersions({ call }, 'a.md')
    expect(call).toHaveBeenLastCalledWith('platform.assistant.file.versions', { path: 'a.md' }, {})
    await restoreAssistantFileVersion({ call }, 'a.md', 'v1', { idempotencyKey: 'k' })
    expect(call).toHaveBeenLastCalledWith(
      'platform.assistant.file.restore',
      { path: 'a.md', versionId: 'v1' },
      { idempotencyKey: 'k' },
    )
    await exportAssistantFile({ call }, 'r/月报.md', { idempotencyKey: 'k2' })
    expect(call).toHaveBeenLastCalledWith(
      'platform.assistant.file.export',
      { path: 'r/月报.md', format: 'docx' },
      { idempotencyKey: 'k2' },
    )
  })
})

describe('U16：版本来源文案', () => {
  const v = (id: string, source: FileVersion['source']): FileVersion => ({
    id,
    bytes: 1,
    source,
    createdAt: '2026-12-15T00:00:00Z',
    current: false,
  })
  it('最早一版由助理写入时显示 "助理新建"，之后的显示 "助理修改"', () => {
    const items = [v('3', 'ai_write'), v('2', 'restore'), v('1', 'ai_write')]
    expect(fileVersionSourceKey(items, 0)).toBe('filePreview.versionSource_ai_write')
    expect(fileVersionSourceKey(items, 1)).toBe('filePreview.versionSource_restore')
    expect(fileVersionSourceKey(items, 2)).toBe('filePreview.versionSource_ai_create')
  })
  it('最早一版是修改前的内容时不算新建；版本已满（可能已清理更早的）时不判断新建', () => {
    expect(fileVersionSourceKey([v('2', 'ai_write'), v('1', 'before_edit')], 1)).toBe(
      'filePreview.versionSource_before_edit',
    )
    const full = Array.from({ length: 20 }, (_, i) => v(String(i), 'ai_write'))
    expect(fileVersionSourceKey(full, 19)).toBe('filePreview.versionSource_ai_write')
  })
})

describe('导出为 Word 直接带下载地址（B11）', () => {
  it('有 downloadUrl 时直接用，不再另调下载接口', () => {
    expect(
      exportedDownload({
        path: 'r/月报.docx',
        name: '月报.docx',
        bytes: 1,
        mime: 'x',
        modifiedAt: '',
        previewable: true,
        source: 'workspace',
        downloadUrl: '/agent/files/tok',
      }),
    ).toEqual({ url: '/agent/files/tok', name: '月报.docx' })
    expect(
      exportedDownload({
        path: 'r/月报.docx',
        name: '月报.docx',
        bytes: 1,
        mime: 'x',
        modifiedAt: '',
        previewable: true,
        source: 'workspace',
      }),
    ).toBeUndefined()
  })
})

describe('文件类型与工具函数', () => {
  it('按扩展名归类', () => {
    expect(fileTypeOf('a.DOCX')).toBe('word')
    expect(fileTypeOf('a.xlsx')).toBe('excel')
    expect(fileTypeOf('a.csv')).toBe('excel')
    expect(fileTypeOf('a.pptx')).toBe('ppt')
    expect(fileTypeOf('a.pdf')).toBe('pdf')
    expect(fileTypeOf('a.png')).toBe('image')
    expect(fileTypeOf('a.md')).toBe('markdown')
    expect(fileTypeOf('a.py')).toBe('code')
    expect(fileTypeOf('a.txt')).toBe('text')
    expect(fileTypeOf('a.zip')).toBe('archive')
    expect(fileTypeOf('Makefile')).toBe('other')
  })
  it('只有 Markdown 可导出 Word', () => {
    expect(canExportDocx('a.md')).toBe(true)
    expect(canExportDocx('a.markdown')).toBe(true)
    expect(canExportDocx('a.txt')).toBe(false)
  })
  it('列字母', () => {
    expect(columnLabel(0)).toBe('A')
    expect(columnLabel(25)).toBe('Z')
    expect(columnLabel(26)).toBe('AA')
    expect(columnLabel(59)).toBe('BH')
  })
})

describe('工作区目录树', () => {
  it('文件夹在前、按名称排序，并标记改动', () => {
    const tree = buildWorkspaceTree(
      [item('b.md'), item('reports/周报.md'), item('reports/2026/月报.docx'), item('a.txt'), item('uploads/x.csv')],
      new Map([['reports/2026/月报.docx', { change: 'created' as const }]]),
    )
    expect(tree.map((n) => n.name)).toEqual(['reports', 'uploads', 'a.txt', 'b.md'])
    const reports = tree[0]
    expect(reports?.kind).toBe('dir')
    expect(reports?.changed).toBe(1)
    expect(reports?.children?.map((n) => n.name)).toEqual(['2026', '周报.md'])
    const monthly = reports?.children?.[0]?.children?.[0]
    expect(monthly?.path).toBe('reports/2026/月报.docx')
    expect(monthly?.change).toBe('created')
  })
  it('只看本对话改动时去掉没有改动的文件与空文件夹', () => {
    const tree = buildWorkspaceTree(
      [item('a.md'), item('r/b.md'), item('u/c.md')],
      new Map([['r/b.md', { change: 'modified' as const }]]),
    )
    const only = filterTreeChanged(tree)
    expect(only.map((n) => n.name)).toEqual(['r'])
    expect(only[0]?.children?.map((n) => n.name)).toEqual(['b.md'])
  })
  it('应用附件形式的产物不进入目录树', () => {
    const tree = buildWorkspaceTree([item('x.pdf', { source: 'artifact' })], new Map())
    expect(tree).toEqual([])
  })
})

describe('本对话的改动', () => {
  it('合并任务文件标记与写文件步骤；新建优先、差异按顺序拼接', () => {
    const m = conversationFileChanges(
      [
        { file: { op: 'write', path: 'r/a.md', created: true, diff: 'd1' } },
        { file: { op: 'edit', path: 'r/a.md', diff: 'd2' } },
        { file: { op: 'edit', path: 'b.md', diff: 'd3' } },
        { file: { op: 'read', path: 'c.md' } },
        { file: { op: 'edit', path: 'bad.md', error: true } },
        {},
      ],
      [item('r/a.md', { change: 'modified' }), item('x.csv', { change: 'created' }), item('y.csv')],
    )
    expect(m.get('r/a.md')).toEqual({ change: 'created', diffs: ['d1', 'd2'] })
    expect(m.get('b.md')).toEqual({ change: 'modified', diffs: ['d3'] })
    expect(m.get('x.csv')).toEqual({ change: 'created', diffs: [] })
    expect(m.get('y.csv')).toEqual({ change: 'changed', diffs: [] })
    expect(m.has('c.md')).toBe(false)
    expect(m.has('bad.md')).toBe(false)
  })
})
