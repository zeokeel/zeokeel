import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { UsagePage } from './UsagePage.tsx'
import { DEFAULT_USAGE_DAYS, type UsageItem, usageQueryKey } from './usageLogic.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const NOW = Date.parse('2026-12-15T00:00:00Z')

afterEach(() => {
  vi.restoreAllMocks()
})

const usage = (over: Partial<UsageItem> = {}): UsageItem => ({
  id: 1,
  at: '2026-12-14T08:00:00Z',
  userId: 'u1',
  purpose: 'data',
  modelId: 'deepseek-v4',
  inputTokens: 1200,
  outputTokens: 340,
  cacheReadTokens: 0,
  cost: 0.12,
  currency: 'CNY',
  ...over,
})

async function renderPage(opts: { items?: UsageItem[]; nextCursor?: string; error?: unknown; lng?: string } = {}) {
  vi.spyOn(Date, 'now').mockReturnValue(NOW)
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  const key = usageQueryKey(DEFAULT_USAGE_DAYS, NOW)
  if (opts.error === undefined) {
    const page = { items: opts.items ?? [], ...(opts.nextCursor ? { nextCursor: opts.nextCursor } : {}) }
    qc.setQueryData(key, { pages: [page], pageParams: [undefined] })
  } else
    await qc.prefetchQuery({
      queryKey: key,
      queryFn: async () => {
        throw opts.error
      },
      retry: false,
    })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <UsagePage />
      </RendererProvider>
    </QueryClientProvider>,
    opts.lng ?? 'zh-CN',
  )
}

describe('/me/usage：用量明细（platform.billing.usage.query）', () => {
  it('默认近 30 天：展示时间范围、明细（时间/用途/模型/输入/输出/成本）、合计与加载更多', async () => {
    const html = await renderPage({
      items: [
        usage(),
        usage({
          id: 2,
          at: '2026-12-13T08:00:00Z',
          purpose: 'build',
          inputTokens: 100,
          outputTokens: 50,
          cost: 1.5,
        }),
        usage({ id: 3, at: '2026-12-12T08:00:00Z', purpose: 'weird', inputTokens: 0, outputTokens: 0, cost: 0 }),
      ],
      nextCursor: 'c2',
    })
    expect(html).toContain('用量明细')
    // 时间范围预设：今日 / 本月 / 近 7/30/90 天（默认近 30 天）
    expect(html).toContain('今日')
    expect(html).toContain('本月')
    expect(html).toContain('近 7 天')
    expect(html).toContain('近 30 天')
    expect(html).toContain('近 90 天')
    // 用途/模型筛选控件（默认全部）
    expect(html).toContain('data-zk="usage-filters"')
    expect(html).toContain('data-zk="usage-purpose-filter"')
    expect(html).toContain('data-zk="usage-model-filter"')
    expect(html).toContain('全部用途')
    expect(html).toContain('全部模型')
    expect(html).not.toContain('data-action="usage-clear-filters"')
    // 用户页不做 CSV 导出，仅提示联系管理员
    expect(html).toContain('data-zk="usage-export-hint"')
    expect(html).toContain('对账 CSV 导出仅平台管理员可用；如需导出请联系管理员。')
    expect(html).not.toContain('data-action="usage-export"')
    expect(html).toContain('时间')
    expect(html).toContain('用途')
    expect(html).toContain('模型')
    expect(html).toContain('输入 tokens')
    expect(html).toContain('输出 tokens')
    expect(html).toContain('费用')
    // 明细
    expect(html).toContain('数据问答')
    expect(html).toContain('构建应用')
    expect(html).toContain('其他')
    expect(html).toContain('deepseek-v4')
    expect(html).toContain('1,200')
    expect(html).toContain('340')
    expect(html).toContain('¥0.12')
    expect(html).toContain('¥1.50')
    // 时间已格式化，不展示原始 ISO 时间
    expect(html).not.toContain('2026-12-14T08:00:00Z')
    // 合计区按用途 / 模型拆分（已加载明细）；本组数据无 personal/skill 任务 → 不显示任务链接
    expect(html).toContain('data-zk="usage-breakdown"')
    expect(html).toContain('按用途 / 模型拆分')
    expect(html).toContain('data-zk="usage-breakdown-purpose"')
    expect(html).toContain('data-zk="usage-breakdown-model"')
    expect(html).toContain('data-zk="usage-task-hint"')
    expect(html).toContain('「查看任务」仅对个人助理 / 技能任务显示')
    expect(html).not.toContain('data-action="usage-task-link"')
    // 合计（已加载明细之和）
    expect(html).toContain('data-zk="usage-totals"')
    expect(html).toContain('已加载记录')
    expect(html).toContain('3 条')
    expect(html).toContain('1,300')
    expect(html).toContain('390')
    expect(html).toContain('¥1.62')
    // 分页
    expect(html).toContain('data-action="usage-load-more"')
    expect(html).toContain('还有更多明细')
  })

  it('首屏说明 "这是什么、我需要做什么"（ADR-236）', async () => {
    const html = await renderPage({ items: [] })
    expect(html).toContain('data-zk="page-guide"')
    expect(html).toContain('这是什么')
    expect(html).toContain('额度不够或费用异常时请联系管理员')
  })

  it('空态：所选时间范围内没有用量记录；不显示合计与加载更多', async () => {
    const html = await renderPage({ items: [] })
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('所选时间范围内没有用量记录')
    expect(html).not.toContain('data-zk="usage-totals"')
    expect(html).not.toContain('data-action="usage-load-more"')
  })

  it('读取失败：ErrorState 与重试，不显示空态', async () => {
    const html = await renderPage({
      error: new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true }),
    })
    expect(html).toContain('data-state="error"')
    expect(html).toContain('data-action="retry"')
    expect(html).not.toContain('所选时间范围内没有用量记录')
  })

  it('加载中：显示骨架屏', async () => {
    const qc = new QueryClient()
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <UsagePage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('ant-skeleton')
    expect(html).toContain('用量明细')
  })

  it('英文文案：标题、范围、筛选、导出提示与空态', async () => {
    const html = await renderPage({ items: [], lng: 'en-US' })
    expect(html).toContain('Usage details')
    expect(html).toContain('Today')
    expect(html).toContain('This month')
    expect(html).toContain('Last 30 days')
    expect(html).toContain('All purposes')
    expect(html).toContain('All models')
    expect(html).toContain('Reconciliation CSV export is available to platform admins only')
    expect(html).toContain('No usage records in the selected range')
    expect(html).not.toContain('用量明细')
  })

  it('任务链接：仅 personal / skill 且 taskId 非空时显示「查看任务」→ /assistant/tasks/:taskId；data 任务不显示', async () => {
    const html = await renderPage({
      items: [
        usage({ id: 1, purpose: 'personal', taskId: 'task-p1' }),
        usage({ id: 2, purpose: 'skill', taskId: 'task-s1', modelId: 'm-skill' }),
        usage({ id: 3, purpose: 'data', taskId: 'task-d1', modelId: 'm-data' }),
        usage({ id: 4, purpose: 'personal', modelId: 'm-no-task' }),
        usage({ id: 5, purpose: 'build', taskId: 'task-b1', modelId: 'm-build' }),
      ],
    })
    expect((html.match(/data-action="usage-task-link"/g) ?? []).length).toBe(2)
    expect(html).toContain('查看任务')
    expect(html).toContain('href="/assistant/tasks/task-p1"')
    expect(html).toContain('href="/assistant/tasks/task-s1"')
    // 非 personal/skill 或缺少 taskId 的不生成链接
    expect(html).not.toContain('/assistant/tasks/task-d1')
    expect(html).not.toContain('/assistant/tasks/task-b1')
    expect(html).toContain('data-zk="usage-task-hint"')
  })

  it('合计区按用途/模型拆分：行内展示条数/tokens/费用；多币种分别展示（不混加）', async () => {
    const html = await renderPage({
      items: [
        usage({
          id: 1,
          purpose: 'data',
          modelId: 'm-b',
          inputTokens: 100,
          outputTokens: 10,
          cost: 0.1,
          currency: 'CNY',
        }),
        usage({
          id: 2,
          purpose: 'personal',
          modelId: 'm-a',
          inputTokens: 50,
          outputTokens: 50,
          cost: 0.2,
          currency: 'CNY',
        }),
        usage({
          id: 3,
          purpose: 'personal',
          modelId: 'm-a',
          inputTokens: 50,
          outputTokens: 50,
          cost: 0.3,
          currency: 'USD',
        }),
        usage({
          id: 4,
          purpose: 'data',
          modelId: 'm-a',
          inputTokens: 200,
          outputTokens: 20,
          cost: 0.4,
          currency: 'CNY',
        }),
      ],
    })
    const row = (zk: string, key: string) =>
      new RegExp(`data-zk="${zk}" data-key="${key}"[^>]*>([\\s\\S]*?)</div>`).exec(html)?.[1] ?? ''
    const dataRow = row('usage-breakdown-purpose', 'data')
    expect(dataRow).toContain('数据问答')
    expect(dataRow).toContain('2 条')
    expect(dataRow).toContain('300')
    expect(dataRow).toContain('30')
    expect(dataRow).toContain('¥0.50')
    const personalRow = row('usage-breakdown-purpose', 'personal')
    expect(personalRow).toContain('个人助理')
    expect(personalRow).toContain('2 条')
    expect(personalRow).toContain('100')
    expect(personalRow).toContain('¥0.20 / $0.30')
    // 按模型：m-a（3 条，CNY 0.60 + USD 0.30）在前，m-b 在后
    const modelA = row('usage-breakdown-model', 'm-a')
    expect(modelA).toContain('m-a')
    expect(modelA).toContain('3 条')
    expect(modelA).toContain('¥0.60 / $0.30')
    const modelB = row('usage-breakdown-model', 'm-b')
    expect(modelB).toContain('m-b')
    expect(modelB).toContain('¥0.10')
    // 明细行：personal 的 taskId 缺失 → 不显示任务链接
    expect(html).not.toContain('data-action="usage-task-link"')
  })
})
