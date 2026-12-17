import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ComposerAttachmentCards, SentAttachments } from './AttachmentCards.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const wrap = (node: ReactNode) =>
  renderHtml(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>,
  )

describe('附件卡片（ADR-431）', () => {
  it('输入框：图片显示缩略图，文件显示名称与大小，都能删除；上传中与失败有状态', async () => {
    const html = await wrap(
      <ComposerAttachmentCards
        items={[
          {
            id: '1',
            name: '截图.png',
            size: 2048,
            kind: 'image',
            status: 'done',
            path: 'uploads/截图.png',
            previewUrl: 'blob:x',
          },
          { id: '2', name: '报价单.xlsx', size: 1572864, kind: 'file', status: 'done', path: 'uploads/报价单.xlsx' },
          { id: '4', name: '周报.docx', size: 10, kind: 'file', status: 'uploading' },
          { id: '3', name: '合同.pdf', size: 10, kind: 'file', status: 'failed' },
        ]}
        seesImages
        onRemove={() => {}}
      />,
    )
    expect(html).toContain('data-zk="assistant-attachments"')
    expect(html).toMatch(/<img[^>]*src="blob:x"/)
    expect(html).toContain('报价单.xlsx')
    expect(html).toContain('1.5 MB')
    expect(html).toContain('data-status="uploading"')
    expect(html).toContain('data-status="failed"')
    expect(html.match(/data-action="assistant-attachment-remove"/g)).toHaveLength(4)
    expect(html).toContain('移除 截图.png')
    expect(html).not.toContain('uploads/')
  })

  it('不能看图且有图片：提示只能读取文件信息；看图时超过 5 张提示', async () => {
    const img = (id: string) => ({ id, name: `${id}.png`, size: 1, kind: 'image' as const, status: 'done' as const })
    const noVision = await wrap(<ComposerAttachmentCards items={[img('a')]} seesImages={false} onRemove={() => {}} />)
    expect(noVision).toContain('当前模型不能直接看图，助理只能读取文件信息')
    const many = await wrap(
      <ComposerAttachmentCards items={['a', 'b', 'c', 'd', 'e', 'f'].map(img)} seesImages onRemove={() => {}} />,
    )
    expect(many).toContain('最多 5 张图片会直接给助理看，其余按文件处理')
    expect(await wrap(<ComposerAttachmentCards items={[]} seesImages onRemove={() => {}} />)).not.toContain(
      'assistant-attachments',
    )
  })

  it('已发送消息：附件卡片可点开预览，不显示路径', async () => {
    const html = await wrap(
      <SentAttachments
        items={[
          { path: 'uploads/a.png', name: 'a.png', size: 1000, kind: 'image', width: 800, height: 600 },
          { path: 'uploads/b.pdf', name: 'b.pdf', size: 2000, kind: 'file' },
        ]}
        onOpen={() => {}}
      />,
    )
    expect(html).toContain('data-zk="chat-user-attachments"')
    expect(html.match(/data-action="assistant-attachment-open"/g)).toHaveLength(2)
    expect(html).toContain('b.pdf')
    expect(html).toContain('800×600')
    expect(html).not.toContain('uploads/')
  })
})
