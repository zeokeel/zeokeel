import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, KB_LIST_KEY, type KbDetail, type KnowledgeBase, kbKey, kbPageKey } from '@zeokeel/api-client'
import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { MemoryRouter, Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { MobileKbListPage, MobileKbPage } from './KnowledgePages.tsx'

// 手机端知识库（U14，ADR-370）：员工只读浏览；管理（导入、编辑、授权）在电脑上
const KB = '00000000-0000-4000-8000-00000000aa01'
const kb = (o: Partial<KnowledgeBase> = {}): KnowledgeBase => ({
  id: KB,
  name: '财务制度',
  description: '报销、差旅、发票',
  icon: '',
  role: 'reader',
  pages: 2,
  sources: 1,
  compileStatus: 'done',
  createdAt: '2026-12-15T00:00:00Z',
  updatedAt: '2026-12-15T00:00:00Z',
  ...o,
})
const detail = (o: Partial<KnowledgeBase> = {}, extra: Partial<KbDetail> = {}): KbDetail => ({
  kb: kb(o),
  pages: [
    { path: 'index', title: '财务制度 · 总览' },
    { path: '差旅/交通标准', title: '交通标准' },
  ],
  ...extra,
})

async function render(node: ReactNode, seed: [readonly unknown[], unknown][], path: string) {
  const qc = new QueryClient()
  for (const [k, v] of seed) qc.setQueryData(k, v)
  const i18n = await createI18n('zh-CN')
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={qc}>
        <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
          <MemoryRouter initialEntries={[path]}>
            <Routes>
              <Route path="/assistant/knowledge" element={node} />
              <Route path="/assistant/knowledge/:kbId" element={node} />
            </Routes>
          </MemoryRouter>
        </RendererProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  )
}
const text = (h: string) => h.replace(/<[^>]+>/g, ' ')

describe('手机端知识库列表', () => {
  it('列出可查看的知识库：名称、简介、页数，点开进入手机版页面', async () => {
    const html = await render(
      <MobileKbListPage />,
      [[KB_LIST_KEY, { items: [kb()], canCreate: false }]],
      '/assistant/knowledge',
    )
    expect(html).toContain('data-zk="m-kb-list"')
    expect(html).toContain('财务制度')
    expect(html).toContain('报销、差旅、发票')
    expect(html).toContain('2 页')
    expect(html).not.toMatch(/platform\.kb|wiki/i)
  })
  it('空状态：说明找管理员开通', async () => {
    const html = await render(
      <MobileKbListPage />,
      [[KB_LIST_KEY, { items: [], canCreate: false }]],
      '/assistant/knowledge',
    )
    expect(html).toContain('还没有可以查看的知识库')
  })
  it('知识库管理员：标出 "可管理"，并说明导入和编辑在电脑上', async () => {
    const html = await render(
      <MobileKbListPage />,
      [[KB_LIST_KEY, { items: [kb({ role: 'admin' })], canCreate: true }]],
      '/assistant/knowledge',
    )
    expect(html).toContain('可管理')
    expect(html).toContain('电脑')
  })
})

describe('手机端知识库页面', () => {
  it('打开总览页：标题只出现一次、正文链接留在手机版内、有目录与搜索', async () => {
    const html = await render(
      <MobileKbPage />,
      [
        [kbKey(KB), detail()],
        [
          kbPageKey(KB, 'index'),
          {
            kbId: KB,
            path: 'index',
            title: '财务制度 · 总览',
            summary: '',
            content: '# 财务制度 · 总览\n\n- 交通标准：[[差旅/交通标准]]',
            sources: [{ id: 's1', title: '差旅制度.docx' }],
            locked: false,
            version: 1,
            editedBy: 'ai',
            createdAt: '2026-12-15T00:00:00Z',
            updatedAt: '2026-12-15T00:00:00Z',
          },
        ],
      ],
      `/assistant/knowledge/${KB}`,
    )
    expect(html).toContain('data-zk="m-kb-page"')
    const view = /data-zk="m-kb-article"(.*)$/s.exec(html)?.[1] ?? ''
    expect(text(view).match(/财务制度 · 总览/g) ?? []).toHaveLength(1)
    expect(text(view)).not.toContain('交通标准：交通标准')
    // 站内链接带 /m 前缀，留在手机版
    expect(view).toContain(`href="/m/assistant/knowledge/${KB}?page=`)
    expect(html).toContain('data-action="m-kb-toc"')
    expect(html).toContain('data-zk="m-kb-search"')
    expect(html).toContain('差旅制度.docx')
  })
  it('整理中还没有页面：显示 "正在整理…"', async () => {
    const html = await render(
      <MobileKbPage />,
      [[kbKey(KB), { kb: kb({ pages: 0, compileStatus: 'running' }), pages: [] }]],
      `/assistant/knowledge/${KB}`,
    )
    expect(html).toContain('正在整理…')
  })
  it('没有内容：说明管理员导入后会出现', async () => {
    const html = await render(
      <MobileKbPage />,
      [[kbKey(KB), { kb: kb({ pages: 0 }), pages: [] }]],
      `/assistant/knowledge/${KB}`,
    )
    expect(html).toContain('这个知识库还没有内容')
  })
})
