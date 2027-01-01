import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MobileAttachmentCards, MobileSentAttachments } from './MobileUpload.tsx'

const wrap = (node: ReactNode) => (
  <QueryClientProvider client={new QueryClient()}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      {node}
    </RendererProvider>
  </QueryClientProvider>
)

// 手机端附件卡片（第 21.14.7 节，ADR-431）
describe('MobileAttachmentCards', () => {
  it('图片缩略图、文件名称与大小，可删除；不显示路径', async () => {
    const html = await renderHtml(
      wrap(
        <MobileAttachmentCards
          items={[
            {
              id: '1',
              name: '拍照.jpg',
              size: 10,
              kind: 'image',
              status: 'done',
              path: 'uploads/拍照.jpg',
              previewUrl: 'blob:y',
            },
            { id: '2', name: '报价单.csv', size: 2048, kind: 'file', status: 'uploading' },
          ]}
          seesImages={false}
          onRemove={() => {}}
        />,
      ),
    )
    expect(html).toContain('data-zk="m-assistant-attachments"')
    expect(html).toMatch(/<img[^>]*src="blob:y"/)
    expect(html).toContain('报价单.csv')
    expect(html).toContain('data-status="uploading"')
    expect(html.match(/data-action="m-attachment-remove"/g)).toHaveLength(2)
    expect(html).toContain('移除 拍照.jpg')
    expect(html).toContain('当前模型不能直接看图，助理只能读取文件信息')
    expect(html).not.toContain('uploads/')
  })
  it('显示已选附件数量，便于知道横向列表里还有内容', async () => {
    const html = await renderHtml(
      wrap(
        <MobileAttachmentCards
          items={[
            { id: '1', name: 'a.png', size: 10, kind: 'image', status: 'done', path: 'uploads/a.png' },
            { id: '2', name: 'b.png', size: 10, kind: 'image', status: 'done', path: 'uploads/b.png' },
            { id: '3', name: 'c.png', size: 10, kind: 'image', status: 'done', path: 'uploads/c.png' },
          ]}
          seesImages
          onRemove={() => {}}
        />,
      ),
    )
    expect(html).toContain('data-zk="m-attachment-count"')
    expect(html).toContain('已选 3 个附件')
    expect(html).toContain('class="m-att-list"')
  })
  it('没有附件不渲染', async () => {
    expect(await renderHtml(wrap(<MobileAttachmentCards items={[]} seesImages onRemove={() => {}} />))).not.toContain(
      'm-assistant-attachments',
    )
  })
  it('已发送消息的附件：点开预览', async () => {
    const html = await renderHtml(
      wrap(<MobileSentAttachments items={[{ path: 'uploads/a.pdf', name: 'a.pdf', size: 1024, kind: 'file' }]} />),
    )
    expect(html).toContain('data-zk="m-chat-user-attachments"')
    expect(html).toContain('a.pdf')
    expect(html).toContain('href="/assistant/files/view?path=uploads%2Fa.pdf"')
  })
})
