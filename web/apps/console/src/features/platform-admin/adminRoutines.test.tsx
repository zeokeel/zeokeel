import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, type Routine } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { adminSections } from '../../shell/consoleNav.ts'
import { ADMIN_ROUTINE_PAGE, AdminRoutinesView, adminRoutinesKey } from './AdminRoutinesPage.tsx'
import { nav } from './routes.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const routine = (over: Partial<Routine> = {}): Routine => ({
  id: 'r1',
  user: { id: 'u1', displayName: '张三' },
  name: '每日待办汇总',
  instruction: '汇总我的待办',
  schedule: { kind: 'workdays', time: '09:00' },
  description: '每个工作日 09:00',
  timezone: 'Asia/Shanghai',
  enabled: true,
  adminPaused: false,
  nextRunAt: '2026-12-16T01:00:00Z',
  createdAt: '2026-12-15T00:00:00Z',
  updatedAt: '2026-12-15T00:00:00Z',
  ...over,
})

describe('管理端员工定时任务（第 21.13.4 节）', () => {
  it('汇总卡片、员工、时间描述、状态与暂停操作', async () => {
    const qc = new QueryClient()
    qc.setQueryData(adminRoutinesKey({}), {
      items: [routine(), routine({ id: 'r2', name: '周报', adminPaused: true, adminPauseReason: '调用量异常' })],
      summary: { total: 2, active: 1, paused: 0, adminPaused: 1, runs7d: 9, failed7d: 1 },
    })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <App>
            <AdminRoutinesView />
          </App>
        </RendererProvider>
      </QueryClientProvider>,
      'zh-CN',
      '/admin/routines',
    )
    for (const s of [
      '员工定时任务',
      '定时任务总数',
      '近 7 天运行',
      '张三',
      '每个工作日 09:00',
      '管理员已暂停',
      '调用量异常',
      '暂停',
      '恢复',
      '查看定时任务用量',
    ])
      expect(html).toContain(s)
    expect(html).not.toContain('platform.agent')
  })

  it('每次取数不超过 admin_list 的上限 100', () => {
    expect(ADMIN_ROUTINE_PAGE).toBeLessThanOrEqual(100)
  })

  it('导航：在 AI 助理分组', () => {
    const item = nav.find((n) => n.path === '/admin/routines')
    expect(item).toBeDefined()
    const sections = adminSections(item ? [item] : [])
    expect(sections[0]?.key).toBe('ai')
  })
})
