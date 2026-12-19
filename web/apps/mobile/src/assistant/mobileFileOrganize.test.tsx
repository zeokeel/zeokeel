import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it, vi } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileOrganizeBody, moveTargets, organizeNameError, submitOrganize } from './mobileFileOrganize.tsx'

const wrap = (node: React.ReactNode) => (
  <QueryClientProvider client={new QueryClient()}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

describe('手机端 "我的文件" 整理：新建文件夹 / 重命名 / 移动（ADR-481，复用 ADR-477 能力）', () => {
  it('移动目标：工作区根 + 已有文件夹（不含文件当前所在文件夹）', () => {
    const paths = ['uploads/a.md', 'reports/2026/b.xlsx', 'c.txt']
    expect(moveTargets(paths, 'uploads/a.md')).toEqual(['', 'reports', 'reports/2026'])
    expect(moveTargets(paths, 'c.txt')).toEqual(['reports', 'reports/2026', 'uploads'])
    expect(moveTargets(paths, 'reports/2026/b.xlsx', ['新建/空'])).toEqual([
      '',
      'reports',
      'uploads',
      '新建',
      '新建/空',
    ])
  })

  it('名称校验与后端一致：新建文件夹可用 / 分级，重命名不可', () => {
    expect(organizeNameError('mkdir', '报告/2026')).toBeUndefined()
    expect(organizeNameError('mkdir', '报告//x')).toBe('required')
    expect(organizeNameError('rename', 'a/b')).toBe('slash')
    expect(organizeNameError('rename', '.hidden')).toBe('dot')
    expect(organizeNameError('rename', '')).toBe('required')
    expect(organizeNameError('rename', 'b.md')).toBeUndefined()
  })

  it('提交调用对应能力并带幂等键', async () => {
    const call = vi.fn(async (cap: string) => (cap.endsWith('mkdir') ? { path: 'x', created: true } : { path: 'y' }))
    const client = { call } as never
    await submitOrganize(client, { mode: 'mkdir' }, '报告/2026', 'k1')
    await submitOrganize(client, { mode: 'rename', target: { path: 'uploads/a.md', name: 'a.md' } }, 'b.md', 'k2')
    await submitOrganize(client, { mode: 'move', target: { path: 'uploads/b.md', name: 'b.md' } }, 'reports', 'k3')
    expect(call.mock.calls).toEqual([
      ['platform.assistant.file.mkdir', { path: '报告/2026' }, { idempotencyKey: 'k1' }],
      ['platform.assistant.file.rename', { path: 'uploads/a.md', name: 'b.md' }, { idempotencyKey: 'k2' }],
      ['platform.assistant.file.move', { path: 'uploads/b.md', dir: 'reports' }, { idempotencyKey: 'k3' }],
    ])
  })

  it('移动面板列出目标文件夹（工作区根在前）', async () => {
    const html = await renderHtml(
      wrap(
        <MobileOrganizeBody
          op={{ mode: 'move', target: { path: 'uploads/a.md', name: 'a.md' } }}
          paths={['uploads/a.md', 'reports/x.md']}
          onClose={() => {}}
          onDone={() => {}}
        />,
      ),
    )
    expect(html).toContain('data-zk="m-files-organize"')
    expect(html).toContain('data-dir="reports"')
    expect(html).toContain('工作区根目录')
  })
})
