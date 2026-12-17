import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import { Route, Routes } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { permsForRoles } from '../../test-fixtures/permissions.fixtures.ts'
import { StudioDesktopOnly, StudioLayout } from './StudioLayout.tsx'

// 窄屏（< 768）下构建工作室只给 "请在电脑上使用" 的提示：不挂载设计器，也不读取草稿 / 测试版等无谓数据
vi.mock('@zeokeel/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@zeokeel/ui')>()
  return { ...actual, useMediaQuery: vi.fn(() => false) }
})

vi.mock('./api.ts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./api.ts')>()
  return {
    ...actual,
    useAppInfo: vi.fn(() => ({ data: undefined })),
    useDraft: vi.fn(() => ({ data: undefined })),
    usePublished: vi.fn(() => ({ data: undefined })),
    useTestEnv: vi.fn(() => ({ data: undefined })),
  }
})

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function renderStudio(qc: QueryClient, path: string) {
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <Routes>
          <Route path="/studio/:app/*" element={<StudioLayout />} />
        </Routes>
      </RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    path,
  )
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('构建工作室的窄屏降级（< 768）', () => {
  it('提示页：标题、一句说明与返回 AI 首页按钮', async () => {
    const html = await renderHtml(<StudioDesktopOnly />)
    expect(html).toContain('data-page="studio-desktop-only"')
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('构建工作室请在电脑上使用')
    expect(html).toContain('请在电脑上打开')
    expect(html).toContain('返回 AI 首页')
    expect(html).toContain('href="/"')
    expect(html).toContain('data-action="studio-desktop-only-home"')
  })

  it('窄屏整页只渲染提示：不挂载设计器外壳，不读取草稿、发布版与测试版', async () => {
    const ui = await import('@zeokeel/ui')
    const api = await import('./api.ts')
    vi.mocked(ui.useMediaQuery).mockReturnValue(true)
    const html = await renderStudio(new QueryClient(), '/studio/crm/model')
    expect(html).toContain('data-page="studio-desktop-only"')
    expect(html).toContain('构建工作室请在电脑上使用')
    expect(html).not.toContain('data-zk="studio"')
    expect(html).not.toContain('data-page="studio-build"')
    // 应用信息查询在窄屏下也不发（enabled=false）
    expect(api.useAppInfo).toHaveBeenCalledWith('crm', false)
    expect(api.useDraft).not.toHaveBeenCalled()
    expect(api.usePublished).not.toHaveBeenCalled()
    expect(api.useTestEnv).not.toHaveBeenCalled()
  })

  it('宽屏（>= 768）：照常进入工作室外壳并读取草稿与测试版', async () => {
    const ui = await import('@zeokeel/ui')
    const api = await import('./api.ts')
    vi.mocked(ui.useMediaQuery).mockReturnValue(false)
    vi.mocked(api.useAppInfo).mockReturnValue({
      data: { key: 'crm', name: '客户管理', myAccess: { develop: true, manage: true } },
    } as never)
    const qc = new QueryClient()
    qc.setQueryData(PERMISSIONS_QUERY_KEY, permsForRoles(['platform_admin']))
    const html = await renderStudio(qc, '/studio/crm/build')
    expect(html).toContain('data-zk="studio"')
    expect(html).not.toContain('data-page="studio-desktop-only"')
    expect(api.useAppInfo).toHaveBeenCalledWith('crm', true)
    expect(api.useDraft).toHaveBeenCalledWith('crm')
    expect(api.useTestEnv).toHaveBeenCalledWith('crm')
  })
})
