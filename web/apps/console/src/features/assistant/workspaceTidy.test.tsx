import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AssistantFileItem, type AssistantFileList, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { PersonalAssistantFilesPage } from './PersonalAssistantFilesPage.tsx'
import { ProcessFilesFold } from './ProcessFilesFold.tsx'
import type { ChatEntry } from './personalAssistant.ts'
import { CommandOutput } from './StepTimeline.tsx'
import { workspaceLocation } from './WorkspaceTidy.tsx'

// 工作区整理（ADR-359～362）："我的文件"默认隐藏助理过程文件、一次性整理提示、对话里过程文件折叠成一行。

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function wrap(qc: QueryClient, node: React.ReactNode) {
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}

const file = (over: Partial<AssistantFileItem> = {}): AssistantFileItem => ({
  path: 'outputs/月报.xlsx',
  name: '月报.xlsx',
  bytes: 4096,
  mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
  modifiedAt: '2026-12-14T09:00:00Z',
  previewable: false,
  source: 'workspace',
  role: 'deliverable',
  ...over,
})

const renderFiles = (data: AssistantFileList, lng = 'zh-CN') => {
  const qc = new QueryClient()
  qc.setQueryData(['platform.assistant.file.list', 'all'], data)
  return renderHtml(wrap(qc, <PersonalAssistantFilesPage />), lng, '/assistant/files')
}

describe('我的文件：助理过程文件默认隐藏（ADR-362）', () => {
  it('有隐藏的过程文件：说明隐藏了几个，并给"显示全部"开关', async () => {
    const html = await renderFiles({
      workspace: { available: true },
      items: [file()],
      truncated: false,
      hiddenCount: 3,
    })
    expect(html).toContain('data-zk="files-process-bar"')
    expect(html).toContain('已隐藏 3 个助理过程文件')
    expect(html).toContain('data-action="files-show-all"')
    expect(html).not.toContain('data-zk="files-tidy-hint"')
    expect(html).not.toContain('deliverable')
  })

  it('没有过程文件：不出现开关，不打扰', async () => {
    const html = await renderFiles({
      workspace: { available: true },
      items: [file()],
      truncated: false,
      hiddenCount: 0,
    })
    expect(html).not.toContain('data-zk="files-process-bar"')
    // 旧版后端没有 hiddenCount 字段
    const old = await renderFiles({ workspace: { available: true }, items: [file()], truncated: false })
    expect(old).not.toContain('data-zk="files-process-bar"')
  })

  it('全部是过程文件时：空态之外仍提示可以显示全部', async () => {
    const html = await renderFiles({ workspace: { available: true }, items: [], truncated: false, hiddenCount: 2 })
    expect(html).toContain('data-action="files-show-all"')
    expect(html).toContain('已隐藏 2 个助理过程文件')
  })

  it('升级后一次性整理提示：说明已收起、没有删除，给"查看并整理"入口', async () => {
    const html = await renderFiles({
      workspace: { available: true },
      items: [file()],
      truncated: false,
      hiddenCount: 5,
      legacyHiddenCount: 4,
    })
    expect(html).toContain('data-zk="files-tidy-hint"')
    expect(html).toContain('4 个')
    expect(html).toContain('没有删除')
    expect(html).toContain('data-action="files-tidy-review"')
    expect(html).toContain('data-action="files-tidy-dismiss"')
  })

  it('U13（ADR-370）：两个按钮在说明文字下方同一行、左对齐，不上下堆叠', async () => {
    const html = await renderFiles({
      workspace: { available: true },
      items: [file()],
      truncated: false,
      hiddenCount: 5,
      legacyHiddenCount: 4,
    })
    const hint = /data-zk="files-tidy-hint"(.*)$/s.exec(html)?.[1] ?? ''
    const row = /<div[^>]*data-zk="files-tidy-actions"[^>]*>/.exec(hint)?.[0] ?? ''
    expect(row).not.toBe('')
    expect(row).not.toContain('flex-direction:column')
    expect(row).toContain('display:flex')
    // 按钮跟在说明文字后面（不在 Alert 右侧的 action 区）
    expect(hint).not.toContain('ant-alert-actions')
    expect(hint.indexOf('没有删除')).toBeLessThan(hint.indexOf('data-action="files-tidy-review"'))
    expect(hint.indexOf('data-action="files-tidy-review"')).toBeLessThan(
      hint.indexOf('data-action="files-tidy-dismiss"'),
    )
  })

  it('英文文案，不出现中文', async () => {
    const html = await renderFiles(
      { workspace: { available: true }, items: [file()], truncated: false, hiddenCount: 3, legacyHiddenCount: 1 },
      'en-US',
    )
    expect(html).toContain('3 assistant working files hidden')
    expect(html).not.toContain('已隐藏')
  })
})

describe('对话里的过程文件折叠成一行（ADR-362）', () => {
  it('折叠时只显示一行"另有 N 个过程文件"', async () => {
    const qc = new QueryClient()
    const html = await renderHtml(
      wrap(qc, <ProcessFilesFold taskId="t1" count={2} renderFile={(f) => <span key={f.path}>{f.name}</span>} />),
    )
    expect(html).toContain('data-action="task-files-process"')
    expect(html).toContain('另有 2 个过程文件')
    expect(html).not.toContain('sum.txt')
  })

  it('没有过程文件：不渲染', async () => {
    const qc = new QueryClient()
    const html = await renderHtml(wrap(qc, <ProcessFilesFold taskId="t1" count={0} renderFile={() => null} />))
    expect(html).toBe('')
  })
})

describe('步骤里的"查看完整输出"（ADR-360）', () => {
  const cmd = (fullOutput: string): ChatEntry => ({
    id: 'c1',
    kind: 'tool',
    taskId: 't1',
    callId: 'c1',
    toolStatus: 'ok',
    capabilityId: 'bash',
    command: 'python3 汇总.py',
    output: { stdout: 'line', exitCode: 0, truncated: true, fullOutput },
  })
  it('完整输出在归档区：给出查看入口，不把内部路径当正文显示', async () => {
    const qc = new QueryClient()
    const html = await renderHtml(wrap(qc, <CommandOutput entry={cmd('/mnt/workspace/.zeokeel/runs/t1/e1.log')} />))
    expect(html).toContain('data-action="step-full-output"')
    expect(html).toContain('查看完整输出')
    expect(html).toContain('data-path=".zeokeel/runs/t1/e1.log"')
    expect(html).not.toContain('&gt;/mnt/workspace/.zeokeel')
    expect(html).not.toMatch(/>[^<]*\.zeokeel[^<]*</)
  })
  it('英文', async () => {
    const qc = new QueryClient()
    const html = await renderHtml(
      wrap(qc, <CommandOutput entry={cmd('/mnt/workspace/.zeokeel/runs/t1/e1.log')} />),
      'en-US',
    )
    expect(html).toContain('View full output')
  })
})

describe('助理内部区域的位置用业务说法（ADR-359、360）', () => {
  it('草稿区与归档区不显示 .zeokeel 与对话编号', () => {
    expect(workspaceLocation('.zeokeel/work/0193a5c0-0000-7000-8000-00000000c001/tmp.csv')).toEqual({
      key: 'workspaceTidy.locScratch',
    })
    expect(workspaceLocation('.zeokeel/runs/t1/e1.log')).toEqual({ key: 'workspaceTidy.locRuns' })
    expect(workspaceLocation('reports/周报.md')).toBeUndefined()
  })
})
