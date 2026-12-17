import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, type Routine } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { RoutinesPage } from './RoutinesPage.tsx'
import { ROUTINES_KEY } from './routines.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const routine = (over: Partial<Routine> = {}): Routine => ({
  id: 'r1',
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

function render(node: React.ReactNode, data?: unknown, lng = 'zh-CN') {
  const qc = new QueryClient()
  if (data) qc.setQueryData(ROUTINES_KEY, data)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <App>{node}</App>
      </RendererProvider>
    </QueryClientProvider>,
    lng,
    '/assistant/routines',
  )
}

const limits = { maxPerUser: 20, minIntervalMinutes: 15, used: 2 }

describe('定时任务页（第 21.13.4 节）', () => {
  it('列表：名称、时间描述、最近一次结果、上限与时区；不显示 cron 或能力名', async () => {
    const html = await render(<RoutinesPage />, {
      items: [
        routine({ lastRun: { id: 'u1', status: 'done', at: '2026-12-15T01:00:00Z', trigger: 'schedule' } }),
        routine({
          id: 'r2',
          name: '周报',
          enabled: false,
          adminPaused: true,
          adminPauseReason: '调用量异常',
          nextRunAt: null,
        }),
      ],
      limits,
      timezone: 'Asia/Shanghai',
    })
    expect(html).toContain('定时任务')
    expect(html).toContain('每日待办汇总')
    expect(html).toContain('每个工作日 09:00')
    expect(html).toContain('已完成')
    expect(html).toContain('已用 2 / 20 个')
    expect(html).toContain('时区 Asia/Shanghai')
    expect(html).toContain('管理员已暂停这个定时任务：调用量异常')
    expect(html).toContain('立即运行')
    expect(html).not.toContain('platform.agent')
    expect(html).not.toMatch(/\* \* \*/)
  })

  it('空状态：三个预设与对话提示', async () => {
    const html = await render(<RoutinesPage />, { items: [], limits: { ...limits, used: 0 }, timezone: 'UTC' })
    expect(html).toContain('还没有定时任务')
    expect(html).toContain('每日待办汇总')
    expect(html).toContain('每周工作整理')
    expect(html).toContain('月度报表提醒')
  })

  it('英文文案', async () => {
    const html = await render(<RoutinesPage />, { items: [routine()], limits, timezone: 'UTC' }, 'en-US')
    expect(html).toContain('Scheduled tasks')
    expect(html).not.toContain('Routine')
    expect(html).toContain('Run now')
  })

  it('事件触发（第 21.13.2 节）：触发方式列为业务描述，下次运行显示 "有事件时"，没有 "立即运行"；日期触发为 "立即检查"', async () => {
    const html = await render(<RoutinesPage />, {
      items: [
        routine({
          id: 'r3',
          name: '签约跟进',
          schedule: { kind: 'daily' },
          trigger: { kind: 'record', app: 'crm', object: 'contract', events: ['created'] },
          description: '当「合同」新建时，且 状态 等于 已签约',
          nextRunAt: null,
          lastRun: {
            id: 'u3',
            status: 'done',
            at: '2026-12-15T01:00:00Z',
            trigger: 'event',
            subjectTitle: '合同「华东」',
          },
        }),
      ],
      limits,
      timezone: 'Asia/Shanghai',
    })
    expect(html).toContain('触发方式')
    expect(html).toContain('当「合同」新建时，且 状态 等于 已签约')
    expect(html).toContain('有事件时')
    expect(html).not.toContain('立即运行')
    expect(html).not.toContain('crm')
    const date = await render(<RoutinesPage />, {
      items: [
        routine({
          id: 'r4',
          trigger: { kind: 'date', app: 'crm', object: 'contract', field: 'end_date', daysBefore: 7 },
          description: '「合同」的 到期日 前 7 天（每天 09:00 检查）',
        }),
      ],
      limits,
      timezone: 'Asia/Shanghai',
    })
    expect(date).toContain('立即检查')
  })
})
