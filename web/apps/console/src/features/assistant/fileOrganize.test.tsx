import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AssistantFileItem, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { entryNameError, moveTargets, UploadProgressBar } from './FileOrganize.tsx'
import { fileOrganizeEnUS, fileOrganizeZhCN } from './fileOrganizeMessages.ts'
import { PersonalAssistantFilesPage } from './PersonalAssistantFilesPage.tsx'

// 工作区整理与大文件上传（第 21.11.1 节，ADR-477）。

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const file = (over: Partial<AssistantFileItem> = {}): AssistantFileItem => ({
  path: 'reports/2026/周报.md',
  name: '周报.md',
  bytes: 10,
  mime: 'text/markdown',
  modifiedAt: '2026-12-14T09:00:00Z',
  previewable: true,
  source: 'workspace',
  ...over,
})

describe('entryNameError：与后端同一规则', () => {
  it.each([
    ['', 'required'],
    ['  ', 'required'],
    ['a/b', 'slash'],
    ['a\\b', 'slash'],
    ['.env', 'dot'],
    ['x'.repeat(201), 'tooLong'],
    ['a\u0001b', 'invalid'],
  ])('%j → %s', (name, want) => {
    expect(entryNameError(name)).toBe(want)
  })
  it('合法名称', () => {
    expect(entryNameError('周报 (终稿).md')).toBeUndefined()
  })
})

describe('moveTargets：可移动到的文件夹', () => {
  it('包含工作区根与已知文件夹，排除文件自身所在文件夹与（移动文件夹时）它自己及其子文件夹', () => {
    const folders = ['reports', 'reports/2026', 'uploads']
    expect(moveTargets(folders, file())).toEqual(['', 'reports', 'uploads'])
    expect(moveTargets(folders, { path: 'reports', kind: 'dir' })).toEqual(['uploads'])
    expect(moveTargets(folders, file({ path: 'a.md' }))).toEqual(['reports', 'reports/2026', 'uploads'])
  })
})

describe('文案', () => {
  it('中英文键一致', () => {
    const keys = (o: object): string[] =>
      Object.entries(o).flatMap(([k, v]) => (typeof v === 'object' ? keys(v).map((x) => `${k}.${x}`) : [k]))
    expect(keys(fileOrganizeEnUS)).toEqual(keys(fileOrganizeZhCN))
  })
})

describe('/assistant/files：新建文件夹、重命名、移动、大文件上传进度', () => {
  it('工作区可用时显示新建文件夹按钮', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.assistant.file.list', 'all'], {
      workspace: { available: true },
      items: [file()],
      truncated: false,
    })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <PersonalAssistantFilesPage />
        </RendererProvider>
      </QueryClientProvider>,
      'zh-CN',
      '/assistant/files',
    )
    expect(html).toContain('data-action="files-mkdir"')
    expect(html).toContain('新建文件夹')
  })

  it('上传进度条显示文件名、百分比与取消', async () => {
    const html = await renderHtml(
      <UploadProgressBar
        progress={{ name: '现场视频.mp4', sent: 512 * 1024 * 1024, total: 1024 * 1024 * 1024 }}
        onCancel={() => {}}
      />,
      'zh-CN',
    )
    expect(html).toContain('现场视频.mp4')
    expect(html).toContain('50%')
    expect(html).toContain('data-action="files-upload-cancel"')
  })
})
