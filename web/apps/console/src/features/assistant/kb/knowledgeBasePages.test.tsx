import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createApiClient,
  KB_LIST_KEY,
  type KbDetail,
  type KbPage,
  type KnowledgeBase,
  kbKey,
  kbPageKey,
} from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../../shared/testing.tsx'
import { KbCompilesTab } from './KbCompilesTab.tsx'
import { KbSettingsTab } from './KbSettingsTab.tsx'
import { KbSourcesTab } from './KbSourcesTab.tsx'
import { KnowledgeBaseListPage } from './KnowledgeBaseListPage.tsx'
import { KnowledgeBasePage } from './KnowledgeBasePage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const KB = '00000000-0000-4000-8000-00000000aa01'

function stripTags(html: string, separator = ''): string {
  let out = ''
  let i = 0
  while (i < html.length) {
    const lt = html.indexOf('<', i)
    if (lt < 0) {
      out += html.slice(i)
      break
    }
    out += html.slice(i, lt)
    const gt = html.indexOf('>', lt + 1)
    if (gt < 0) {
      out += html.slice(lt)
      break
    }
    out += separator
    i = gt + 1
  }
  return out
}

const kb = (over: Partial<KnowledgeBase> = {}): KnowledgeBase => ({
  id: KB,
  name: '销售手册',
  description: '报价、合同与回款规范',
  icon: '',
  role: 'reader',
  pages: 3,
  sources: 2,
  compileStatus: 'done',
  createdAt: '2026-12-15T00:00:00Z',
  updatedAt: '2026-12-15T00:00:00Z',
  ...over,
})

const page = (over: Partial<KbPage> = {}): KbPage => ({
  kbId: KB,
  path: 'index',
  title: '总览',
  summary: '',
  content: '本知识库包括 [[报价/标准报价]]。',
  sources: [{ id: 's1', title: '报价规范.docx' }],
  locked: false,
  version: 3,
  editedBy: 'ai',
  createdAt: '2026-12-15T00:00:00Z',
  updatedAt: '2026-12-15T00:00:00Z',
  ...over,
})

const detail = (over: Partial<KnowledgeBase> = {}, extra: Partial<KbDetail> = {}): KbDetail => ({
  kb: kb(over),
  pages: [
    { path: 'index', title: '总览' },
    { path: '报价/标准报价', title: '标准报价' },
    { path: '合同/审批流程', title: '审批流程', humanEdited: true },
  ],
  ...extra,
})

type Seed = [readonly unknown[], unknown][]

function render(node: ReactNode, seed: Seed, path = '/assistant/knowledge', lng = 'zh-CN') {
  const qc = new QueryClient()
  for (const [k, v] of seed) qc.setQueryData(k, v)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <App>
          <Routes>
            <Route path="/assistant/knowledge" element={node} />
            <Route path="/assistant/knowledge/:kbId" element={node} />
          </Routes>
        </App>
      </RendererProvider>
    </QueryClientProvider>,
    lng,
    path,
  )
}

describe('知识库列表（第 22 章）', () => {
  it('员工：只看到被授权的知识库，没有新建按钮，不显示资料数与整理状态', async () => {
    const html = await render(<KnowledgeBaseListPage />, [
      [KB_LIST_KEY, { items: [kb({ compileStatus: 'running' })], canCreate: false }],
    ])
    expect(html).toContain('销售手册')
    expect(html).toContain('报价、合同与回款规范')
    expect(html).toContain('3 页')
    expect(html).not.toContain('新建知识库')
    expect(html).not.toContain('正在整理')
    expect(html).not.toContain('份资料')
    expect(html).toContain(`/assistant/knowledge/${KB}`)
  })

  it('员工空状态：说明找管理员授权，不出现技术术语', async () => {
    const html = await render(<KnowledgeBaseListPage />, [[KB_LIST_KEY, { items: [], canCreate: false }]])
    expect(html).toContain('还没有可以查看的知识库')
    expect(html).not.toContain('新建知识库')
    expect(html).not.toMatch(/platform\.kb|wiki|LLM/i)
  })

  it('平台管理员空状态：引导新建', async () => {
    const html = await render(<KnowledgeBaseListPage />, [[KB_LIST_KEY, { items: [], canCreate: true }]])
    expect(html).toContain('新建知识库')
  })

  it('知识库管理员：卡片标出「可管理」与整理状态', async () => {
    const html = await render(<KnowledgeBaseListPage />, [
      [KB_LIST_KEY, { items: [kb({ role: 'admin', compileStatus: 'failed' })], canCreate: false }],
    ])
    expect(html).toContain('可管理')
    expect(html).toContain('整理失败')
  })

  it('英文文案', async () => {
    const html = await render(
      <KnowledgeBaseListPage />,
      [[KB_LIST_KEY, { items: [], canCreate: true }]],
      '/assistant/knowledge',
      'en-US',
    )
    expect(html).toContain('New knowledge base')
  })
})

describe('一个知识库（第 22.3 节）', () => {
  it('员工只读：目录、总览页正文、来源；没有编辑、导入、设置', async () => {
    const html = await render(
      <KnowledgeBasePage />,
      [
        [KB_LIST_KEY, { items: [kb()], canCreate: false }],
        [kbKey(KB), detail()],
        [kbPageKey(KB, 'index'), page()],
      ],
      `/assistant/knowledge/${KB}`,
    )
    expect(html).toContain('销售手册')
    expect(html).toContain('总览')
    expect(html).toContain('报价规范.docx')
    // [[路径]] 换成站内链接
    expect(html).toContain(`/assistant/knowledge/${KB}?page=`)
    expect(html).not.toContain('导入资料')
    expect(html).not.toContain('编辑')
    expect(html).not.toContain('设置与授权')
    expect(html).not.toContain('历史版本')
  })

  it('知识库管理员：有导入、重新整理、资料 / 整理记录 / 设置与授权，页面可编辑与看历史', async () => {
    const html = await render(
      <KnowledgeBasePage />,
      [
        [KB_LIST_KEY, { items: [kb({ role: 'admin' })], canCreate: false }],
        [kbKey(KB), detail({ role: 'admin' })],
        [
          kbPageKey(KB, 'index'),
          page({ humanEditedAt: '2026-12-15T00:00:00Z', editedBy: 'human', editorName: '张三' }),
        ],
      ],
      `/assistant/knowledge/${KB}`,
    )
    expect(html).toContain('导入资料')
    expect(html).toContain('重新整理')
    expect(html).toContain('资料')
    expect(html).toContain('整理记录')
    expect(html).toContain('设置与授权')
    expect(html).toContain('编辑')
    expect(html).toContain('历史版本')
    expect(html).toContain('张三')
    expect(html).toContain('含人工编辑')
  })

  it('整理进行中：管理员看到进度横幅', async () => {
    const html = await render(
      <KnowledgeBasePage />,
      [
        [KB_LIST_KEY, { items: [], canCreate: false }],
        [
          kbKey(KB),
          detail(
            { role: 'admin' },
            {
              lastCompile: {
                id: 'c1',
                kbId: KB,
                mode: 'incremental',
                status: 'running',
                sourceIds: ['s1'],
                summary: '',
                changes: [],
                log: [{ at: '2026-12-15T00:00:00Z', text: '阅读资料「报价规范」' }],
                modelCalls: 1,
                inputTokens: 0,
                outputTokens: 0,
                createdAt: '2026-12-15T00:00:00Z',
              },
            },
          ),
        ],
        [kbPageKey(KB, 'index'), page()],
      ],
      `/assistant/knowledge/${KB}`,
    )
    expect(html).toContain('正在整理')
    expect(html).toContain('阅读资料「报价规范」')
  })

  it('还没有内容：员工看到说明，管理员看到导入入口', async () => {
    const reader = await render(
      <KnowledgeBasePage />,
      [
        [KB_LIST_KEY, { items: [], canCreate: false }],
        [kbKey(KB), { kb: kb({ pages: 0 }), pages: [] }],
      ],
      `/assistant/knowledge/${KB}`,
    )
    expect(reader).toContain('这个知识库还没有内容')
    expect(reader).not.toContain('导入第一份资料')
    const admin = await render(
      <KnowledgeBasePage />,
      [
        [KB_LIST_KEY, { items: [], canCreate: false }],
        [kbKey(KB), { kb: kb({ pages: 0, role: 'admin' }), pages: [] }],
      ],
      `/assistant/knowledge/${KB}`,
    )
    expect(admin).toContain('导入第一份资料')
  })
})

describe('知识库走查修复（B14、U11，ADR-370）', () => {
  const running = (status: 'queued' | 'running', log: { at: string; text: string }[] = []) => ({
    id: 'c1',
    kbId: KB,
    mode: 'incremental' as const,
    status,
    sourceIds: ['s1'],
    summary: '',
    changes: [],
    log,
    modelCalls: 1,
    inputTokens: 0,
    outputTokens: 0,
    createdAt: '2026-12-15T00:00:00Z',
  })

  it('B14：整理中还没有页面时，页面区显示 "正在整理…"，不显示 "导入第一份资料" 空态（员工与管理员）', async () => {
    for (const role of ['admin', 'reader'] as const) {
      const html = await render(
        <KnowledgeBasePage />,
        [
          [KB_LIST_KEY, { items: [], canCreate: false }],
          [kbKey(KB), { kb: kb({ pages: 0, role }), pages: [], lastCompile: running('running') }],
        ],
        `/assistant/knowledge/${KB}`,
      )
      expect(html, role).toContain('data-zk="kb-pages-compiling"')
      expect(html, role).toContain('正在整理…')
      expect(html, role).not.toContain('导入第一份资料')
      expect(html, role).not.toContain('这个知识库还没有内容')
    }
  })

  it('U11：整理横幅不重复 "正在整理"', async () => {
    const html = await render(
      <KnowledgeBasePage />,
      [
        [KB_LIST_KEY, { items: [], canCreate: false }],
        [kbKey(KB), detail({ role: 'admin' }, { lastCompile: running('running', [{ at: 'x', text: '查看目录' }]) })],
        [kbPageKey(KB, 'index'), page()],
      ],
      `/assistant/knowledge/${KB}`,
    )
    const banner = /data-zk="kb-compile-running"(.*?)<\/div><\/div><\/div>/s.exec(html)?.[0] ?? html
    const text = stripTags(banner)
    expect(text).toContain('正在整理：查看目录')
    expect(text.match(/正在整理/g) ?? []).toHaveLength(1)
  })

  it('U11：页面正文开头与标题相同的一级标题不再显示第二次；重复的链接前缀去掉', async () => {
    const html = await render(
      <KnowledgeBasePage />,
      [
        [KB_LIST_KEY, { items: [], canCreate: false }],
        [kbKey(KB), detail()],
        [
          kbPageKey(KB, 'index'),
          page({
            title: '销售手册 · 总览',
            content: '# 销售手册 · 总览\n\n本库包括报价。\n\n## 相关页面\n\n- 标准报价：[[报价/标准报价]]',
          }),
        ],
      ],
      `/assistant/knowledge/${KB}`,
    )
    const view = /data-zk="kb-page-view"(.*)$/s.exec(html)?.[1] ?? ''
    expect(view.match(/销售手册 · 总览/g) ?? []).toHaveLength(1)
    expect(view).toContain('本库包括报价。')
    expect(stripTags(view)).not.toContain('标准报价：标准报价')
  })

  it('U11：整理记录的摘要与过程不出现内部路径 "index"', async () => {
    const html = await render(<KbCompilesTab kbId={KB} />, [
      [
        ['platform.kb.compile.list', KB],
        {
          items: [
            {
              ...running('running', [{ at: 'x', text: '阅读页面「index」' }]),
              status: 'done',
              summary: '另外新建了总览页 index。',
              changes: [{ op: 'create', path: 'index', title: '总览' }],
            },
          ],
        },
      ],
    ])
    expect(html).toContain('另外新建了总览页。')
    expect(stripTags(html)).not.toMatch(/(^|[^A-Za-z])index([^A-Za-z]|$)/)
  })
})

describe('授权用词统一（U6，ADR-370）', () => {
  it('授权类型统一为 "员工 / 用户组 / 部门 / 全体员工"，选择器默认 "员工"，列表标签一致', async () => {
    const d = detail(
      { role: 'admin' },
      {
        grants: [
          { type: 'user', id: 'u1', name: '张三' },
          { type: 'department', id: 'd1', name: '销售部' },
          { type: 'group', id: 'g1', name: '华东组' },
        ],
      },
    )
    const html = await render(<KbSettingsTab detail={d} platformAdmin />, [])
    const text = stripTags(html, ' ')
    expect(text).not.toMatch(/(^|\s)用户(\s|$)/)
    expect(text).not.toContain('部门（含下级）')
    expect(text).toMatch(/张三\s+员工/)
    expect(text).toMatch(/销售部\s+部门/)
    expect(text).toMatch(/华东组\s+用户组/)
    // 类型选择默认 "员工"
    expect(html).toMatch(/ant-select-content[^>]*>[^<]*员工|title="员工"/)
  })
})

describe('管理页签', () => {
  it('资料：状态、失败原因（扫描版 PDF）', async () => {
    const html = await render(<KbSourcesTab kbId={KB} onImport={() => {}} />, [
      [
        ['platform.kb.source.list', KB],
        {
          items: [
            {
              id: 's1',
              title: '报价规范',
              kind: 'file',
              fileName: '报价规范.docx',
              bytes: 20480,
              chars: 3200,
              status: 'compiled',
              importerName: '李四',
              importedAt: '2026-12-15T00:00:00Z',
            },
            {
              id: 's2',
              title: '扫描件',
              kind: 'file',
              fileName: 'scan.pdf',
              bytes: 1024,
              chars: 0,
              status: 'failed',
              error: '这份 PDF 是扫描件（图片），读不出文字；暂不支持图片文字识别',
              importedAt: '2026-12-15T00:00:00Z',
            },
          ],
        },
      ],
    ])
    expect(html).toContain('已整理')
    expect(html).toContain('导入失败')
    expect(html).toContain('扫描件（图片）')
    expect(html).toContain('20 KB')
    expect(html).toContain('李四')
  })

  it('整理记录：改动页面可点开，人工编辑过的页面提示复核', async () => {
    const html = await render(<KbCompilesTab kbId={KB} />, [
      [
        ['platform.kb.compile.list', KB],
        {
          items: [
            {
              id: 'c1',
              kbId: KB,
              mode: 'incremental',
              status: 'done',
              requesterName: '李四',
              sourceIds: ['s1'],
              summary: '新增标准报价，修订审批流程',
              changes: [
                { op: 'create', path: '报价/标准报价', title: '标准报价' },
                { op: 'update', path: '合同/审批流程', title: '审批流程', humanEdited: true },
              ],
              log: [],
              modelCalls: 3,
              inputTokens: 100,
              outputTokens: 50,
              createdAt: '2026-12-15T00:00:00Z',
            },
          ],
        },
      ],
    ])
    expect(html).toContain('已整理')
    expect(html).toContain('新增标准报价，修订审批流程')
    expect(html).toContain('建议复核')
    expect(html).toContain('李四')
    expect(html).toContain(`/assistant/knowledge/${KB}?page=`)
  })

  it('设置：普通知识库管理员不能改管理员、不能删除知识库', async () => {
    const d = detail(
      { role: 'admin' },
      { admins: [{ id: 'u1', name: '李四' }], grants: [{ type: 'department', id: 'd1', name: '销售部' }] },
    )
    const html = await render(<KbSettingsTab detail={d} platformAdmin={false} />, [])
    expect(html).toContain('销售部')
    expect(html).toContain('李四')
    expect(html).not.toContain('保存管理员')
    expect(html).not.toContain('删除知识库')
    const admin = await render(<KbSettingsTab detail={d} platformAdmin />, [])
    expect(admin).toContain('保存管理员')
    expect(admin).toContain('删除知识库')
  })
})
