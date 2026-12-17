import type { AssistantFileItem } from '@zeokeel/api-client'
import { App } from 'antd'
import { describe, expect, it, vi } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ContextFileCard } from './ContextFileCard.tsx'

const file = (over: Partial<AssistantFileItem> = {}): AssistantFileItem =>
  ({
    path: 'outputs/1到100质数统计报告.md',
    name: '1到100质数统计报告.md',
    bytes: 1126,
    source: 'workspace',
    change: 'created',
    ...over,
  }) as AssistantFileItem

const actions = { busy: undefined, download: vi.fn(), open: vi.fn(), saveToRecord: vi.fn(), modal: null }

describe('对话右栏 "产出的文件"（B8，ADR-369）', () => {
  it('窄栏卡片：文件名单独占一行、按钮只用图标（不带文字），不会把文件名挤成逐字竖排', async () => {
    const html = await renderHtml(
      <App>
        <ContextFileCard file={file()} actions={actions} canRead />
      </App>,
    )
    expect(html).toContain('data-zk="assistant-context-file"')
    expect(html).toContain('1到100质数统计报告.md')
    // 三个操作都在，但都是图标按钮，带无障碍名称
    for (const a of ['assistant-file-preview', 'assistant-file-save-to', 'assistant-file-download'])
      expect(html).toContain(`data-action="${a}"`)
    expect(html).toMatch(
      /data-action="assistant-file-save-to"[^>]*aria-label="保存到…"|aria-label="保存到…"[^>]*data-action="assistant-file-save-to"/,
    )
    expect(html).not.toMatch(/<span>保存到…<\/span>/)
    expect(html).not.toMatch(/<span>下载<\/span>/)
    // 文件名不能用逐字断行（overflow-wrap:anywhere 在窄栏里会逐字断开），改为整行省略 + title 提示
    expect(html).not.toContain('overflow-wrap:anywhere')
    expect(html).toMatch(/title="outputs\/1到100质数统计报告.md"/)
    // 大小不拆行
    expect(html).toContain('white-space:nowrap')
  })

  it('不可读的文件：不显示预览/保存/下载按钮，写明原因', async () => {
    const html = await renderHtml(
      <App>
        <ContextFileCard file={file()} actions={actions} canRead={false} />
      </App>,
    )
    expect(html).not.toContain('data-action="assistant-file-download"')
    expect(html).toContain('暂不能下载')
  })
})
