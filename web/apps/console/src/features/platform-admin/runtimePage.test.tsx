import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError, createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { permsForRoles } from '../../test-fixtures/permissions.fixtures.ts'
import { GcOutcome, RuntimeDetailView, RuntimeEventTimeline, RuntimePage } from './RuntimePage.tsx'
import {
  RUNTIME_EGRESS_KEY,
  type RuntimeEgressItem,
  type RuntimeEventItem,
  type RuntimeItem,
  type RuntimeListFilter,
  runtimeListKey,
} from './runtimeLogic.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const ORG = {
  departments: [
    {
      id: 'd1',
      name: '研发部',
      parentId: null,
      status: 'active',
      members: [
        { id: 'u-1', username: 'zhangsan', displayName: '张三' },
        { id: 'u-2', username: 'lisi', displayName: '李四' },
      ],
      children: [],
    },
  ],
}

const me = (roles: string[] = ['platform_admin']) => ({
  id: 'me-1',
  username: 'admin',
  displayName: '管理员',
  email: null,
  phone: null,
  status: 'active',
  locale: 'zh-CN',
  timezone: 'Asia/Shanghai',
  managerId: null,
  isService: false,
  departments: [],
  createdAt: '',
  updatedAt: '',
  lastLoginAt: null,
  platformRoles: roles,
})

const runtime = (over: Partial<RuntimeItem> = {}): RuntimeItem => ({
  id: 'rt-1',
  userId: 'u-1',
  sessionId: '11111111-1111-7111-8111-111111111111',
  state: 'running',
  hostUid: 165530,
  baseImage: 'abc123',
  cpuMillis: 1500,
  memoryMb: 1024,
  diskMb: 2048,
  pidsLimit: 256,
  lastActiveAt: '2026-12-15T07:55:00Z',
  expiresAt: '2030-12-15T16:00:00Z',
  createdAt: '2026-12-15T07:00:00Z',
  ...over,
})

const egress = (over: Partial<RuntimeEgressItem> = {}): RuntimeEgressItem => ({
  taskId: 'abcdef12-1111-7111-8111-111111111111',
  userId: 'u-1',
  host: 'api.example.com',
  port: 443,
  requestCount: 3,
  bytesOut: 300,
  bytesIn: 110,
  firstAt: '2026-12-15T07:50:00Z',
  lastAt: '2026-12-15T07:55:00Z',
  ...over,
})

async function renderPage(
  opts: {
    runtimes?: RuntimeItem[]
    nextCursor?: string
    egress?: RuntimeEgressItem[]
    egressNextCursor?: string
    listError?: unknown
    meError?: unknown
    roles?: string[]
    lng?: string
    filter?: RuntimeListFilter
  } = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  qc.setQueryData(['platform.org.tree', 'members'], ORG)
  qc.setQueryData(['platform.org.tree', false], ORG)
  if (opts.meError !== undefined) {
    for (const queryKey of [['platform.user.me'], PERMISSIONS_QUERY_KEY]) {
      await qc.prefetchQuery({
        queryKey,
        queryFn: async () => {
          throw opts.meError
        },
        retry: false,
      })
    }
  } else {
    qc.setQueryData(['platform.user.me'], me(opts.roles))
    qc.setQueryData(PERMISSIONS_QUERY_KEY, permsForRoles(opts.roles ?? ['platform_admin']))
  }
  const filter = opts.filter ?? {}
  if (opts.listError === undefined) {
    qc.setQueryData(runtimeListKey(filter), {
      pages: [{ items: opts.runtimes ?? [], ...(opts.nextCursor ? { nextCursor: opts.nextCursor } : {}) }],
      pageParams: [undefined],
    })
  } else {
    await qc.prefetchQuery({
      queryKey: runtimeListKey(filter),
      queryFn: async () => {
        throw opts.listError
      },
      retry: false,
    })
  }
  if (opts.listError === undefined) {
    qc.setQueryData(RUNTIME_EGRESS_KEY, {
      pages: [{ items: opts.egress ?? [], ...(opts.egressNextCursor ? { nextCursor: opts.egressNextCursor } : {}) }],
      pageParams: [undefined],
    })
  }
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <RuntimePage />
      </RendererProvider>
    </QueryClientProvider>,
    opts.lng ?? 'zh-CN',
  )
}

describe('/admin/runtime：概览、运行时列表与出网流量', () => {
  it('平台管理员：概览计数 + 列表（用户/会话/状态/占用/最后活动/到期）+ 出网流量 + 唯一主按钮（预览回收）', async () => {
    const html = await renderPage({
      runtimes: [
        runtime({
          id: 'rt-run',
          sessionId: '11111111-1111-7111-8111-111111111111',
          usedMB: 1900,
          limitMB: 2048,
          state: 'running',
          expiresAt: '2030-12-15T16:00:00Z',
        }),
        runtime({
          id: 'rt-expired',
          userId: 'u-2',
          sessionId: '22222222-2222-7222-8222-222222222222',
          state: 'running',
          expiresAt: '2020-01-01T00:00:00Z',
        }),
        runtime({
          id: 'rt-stop',
          sessionId: '33333333-3333-7333-8333-333333333333',
          state: 'stopped',
        }),
        runtime({
          id: 'rt-fail',
          userId: 'u-2',
          sessionId: '44444444-4444-7444-8444-444444444444',
          state: 'failed',
        }),
        runtime({
          id: 'rt-create',
          sessionId: '55555555-5555-7555-8555-555555555555',
          state: 'creating',
        }),
      ],
      nextCursor: 'r-c2',
      egress: [egress()],
      egressNextCursor: 'e-c2',
    })
    expect(html).toContain('运行环境')
    // 状态卡（ADR-214）：可以使用 + 使用概况（运行中 2 / 最近活跃人数 / 已加载 5 / 失败 1）
    expect(html).toContain('data-zk="runtime-status"')
    expect(html).toContain('data-status="ok"')
    expect(html).toContain('可以使用')
    expect(html).toContain('data-zk="runtime-overview"')
    expect(html).toMatch(/data-zk="runtime-summary-total"[^>]*data-count="5"/)
    expect(html).toMatch(/data-zk="runtime-summary-running"[^>]*data-count="2"/)
    expect(html).toMatch(/data-zk="runtime-summary-users"/)
    expect(html).toMatch(/data-zk="runtime-summary-failed"[^>]*data-count="1"/)
    expect(html).toContain('概览只统计已加载的 5 条')
    // 页签：会话 / 出网记录 / 空间回收（首屏只渲染会话页签）
    expect(html).toContain('运行中的会话')
    expect(html).toContain('出网记录')
    expect(html).toContain('空间回收')
    // 软件源页签（ADR-418）：显示当前使用的 npm / PyPI 源，可修改
    expect(html).toContain('软件源')
    // 主视图不出现技术词
    expect(html).not.toContain('upper')
    expect(html).not.toContain('GC')
    expect(html).not.toContain('Dry run')
    // 列表：显示名、短会话、业务化状态、占用、格式化时间；不展示原始 ISO 时间
    expect(html).toContain('data-zk="runtime-list"')
    expect(html).toContain('张三')
    expect(html).toContain('李四')
    expect(html).toContain('11111111')
    expect(html).toContain('运行中')
    expect(html).toContain('已停止')
    expect(html).toContain('创建中')
    expect(html).toContain('1.5 核')
    // 占用列：内存与磁盘 ≥ 1024 MB 用 GB 简写，并保持单行；最后活动时间不折行；行高接近 44（middle）
    expect(html).toContain('1.5 核 · 1 GB 内存 · 2 GB 磁盘 · 256 个进程')
    expect(html).toMatch(/data-zk="runtime-resources"[^>]*style="[^"]*white-space:nowrap/)
    expect(html).toMatch(/data-zk="runtime-last-active"[^>]*style="[^"]*white-space:nowrap/)
    expect(html).toContain('ant-table-medium')
    // 员工工作区占用 / 上限（runtime.list 新增 usedMB/limitMB）；接近上限标注
    expect(html).toContain('data-zk="runtime-workspace"')
    expect(html).toContain('1900 MB / 2048 MB')
    expect(html).toContain('接近上限')
    expect(html).toContain('已过期')
    expect(html).not.toContain('2026-12-15T07:55:00Z')
    // 行操作：详情外露；停止/重置在更多菜单（危险确认）
    expect((html.match(/data-action="runtime-detail"/g) ?? []).length).toBe(5)
    expect((html.match(/data-action="row-more"/g) ?? []).length).toBe(5)
    expect(html).not.toContain('data-action="runtime-stop"')
    expect(html).toContain('data-action="runtime-load-more"')
    expect(html).toContain('全部状态')
  })

  it('空态：列表有业务化空态', async () => {
    const html = await renderPage({ runtimes: [], egress: [] })
    expect(html).toMatch(/data-zk="runtime-summary-total"[^>]*data-count="0"/)
    expect(html).toContain('还没有用户隔离运行时')
    expect(html).not.toContain('data-action="runtime-load-more"')
  })

  it('runtime.* 返回 unavailable：状态卡「服务器环境不支持，已自动停用」，原因原文折叠在技术详情；隐藏列表与回收', async () => {
    const html = await renderPage({
      listError: new ApiError(503, {
        code: 'unavailable',
        message: '用户隔离运行时已禁用：cgroup 不可用',
        hint: '修复 `zeokeel runtime doctor` 报告的问题后重启；未启用期间 runtime.* 能力不可用（20.2.5）',
        retryable: false,
      }),
    })
    expect(html).toContain('data-zk="runtime-unsupported"')
    expect(html).toContain('data-status="unsupported"')
    expect(html).toContain('服务器环境不支持，已自动停用')
    expect(html).toContain('data-zk="runtime-tech"')
    expect(html).toContain('用户隔离运行时已禁用：cgroup 不可用')
    expect(html).not.toContain('data-zk="runtime-list"')
    expect(html).not.toContain('data-action="runtime-gc-preview"')
    expect(html).not.toContain('data-state="error"')
    expect(html).not.toContain('平台内部错误')
  })

  it('其他错误：ErrorState + 重试，不误报为不支持沙箱', async () => {
    const html = await renderPage({
      listError: new ApiError(500, { code: 'internal', message: 'boom', retryable: false, traceId: 'r-1' }),
    })
    expect(html).toContain('data-state="error"')
    expect(html).toContain('data-action="retry"')
    expect(html).not.toContain('data-zk="runtime-unsupported"')
  })

  it('加载中：显示骨架屏', async () => {
    const qc = new QueryClient()
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <RuntimePage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('ant-skeleton')
    expect(html).toContain('运行环境')
    expect(html).toContain('data-state="loading"')
    expect(html).not.toContain('data-zk="runtime-overview"')
    expect(html).not.toContain('data-zk="runtime-list"')
  })

  it('英文文案：标题与状态', async () => {
    const html = await renderPage({ runtimes: [], egress: [], lng: 'en-US' })
    expect(html).toContain('Sandbox')
    expect(html).toContain('No user runtimes yet')
    expect(html).toContain('Free up space')
    expect(html).not.toContain('运行环境')
  })

  it('非 platform_admin 直访（auditor / org_admin / 普通用户）：无权限状态 + 返回工作台，不渲染管理内容', async () => {
    for (const roles of [['auditor'], ['org_admin'], ['app_creator'], []]) {
      const html = await renderPage({ roles, runtimes: [runtime()], egress: [egress()] })
      expect(html).toContain('data-zk="runtime-no-access"')
      expect(html).toContain('data-state="forbidden"')
      expect(html).toContain('无权访问该页面')
      expect(html).toContain('用户运行时仅平台管理员可查看与管理')
      expect(html).toContain('data-action="no-access-home"')
      expect(html).toContain('href="/"')
      // 不渲染任何管理内容（列表/概览/GC/出网/详情）
      expect(html).not.toContain('data-zk="runtime-overview"')
      expect(html).not.toContain('data-zk="runtime-list"')
      expect(html).not.toContain('data-zk="runtime-gc"')
      expect(html).not.toContain('data-zk="runtime-egress"')
      expect(html).not.toContain('data-action="runtime-gc-preview"')
      expect(html).not.toContain('data-action="runtime-gc-run"')
      expect(html).not.toContain('预览回收')
      expect(html).not.toContain('运行时列表')
      // 仅「返回工作台」一个主按钮
      expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
    }
  })

  it('身份读取失败：ErrorState + 重试，不误报为无权限或管理内容', async () => {
    const html = await renderPage({
      meError: new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true }),
    })
    expect(html).toContain('data-zk="runtime-page"')
    expect(html).toContain('data-state="error"')
    expect(html).toContain('data-action="retry"')
    expect(html).not.toContain('data-zk="runtime-no-access"')
    expect(html).not.toContain('data-zk="runtime-overview"')
    expect(html).not.toContain('data-action="runtime-gc-preview"')
  })
})

describe('事件时间线与详情视图', () => {
  const events: RuntimeEventItem[] = [
    { at: '2026-12-15T07:00:00Z', kind: 'create', actor: 'u-1', detail: { hostUid: 165530, baseImage: 'abc123' } },
    { at: '2026-12-15T07:00:01Z', kind: 'start', actor: null, detail: { hostUid: 165530 } },
    {
      at: '2026-12-15T07:10:00Z',
      kind: 'reset',
      actor: 'u-1',
      detail: { prevState: 'running', newHostUid: 165531, reason: '管理员重置' },
    },
    { at: '2026-12-15T07:11:00Z', kind: 'fail', detail: { stage: 'start', error: '启动失败：cgroup 不可用' } },
    { at: '2026-12-15T07:12:00Z', kind: 'kill' },
    { at: '2026-12-15T07:13:00Z', kind: 'expire' },
    { at: '2026-12-15T07:14:00Z', kind: 'stop' },
    { at: '2026-12-15T07:15:00Z', kind: 'weird' },
  ]

  it('事件时间线：业务化动作/色调、actor 显示名与系统、detail 键值（跳过 baseImage、状态值业务化）', async () => {
    const html = await renderHtml(
      <RuntimeEventTimeline events={events} userName={(id) => (id === 'u-1' ? '张三' : (id ?? ''))} />,
    )
    expect(html).toContain('data-zk="runtime-events"')
    expect(html).toContain('事件时间线')
    for (const label of ['创建', '启动', '重置', '失败', '强制结束', '过期', '停止', '其他事件']) {
      expect(html).toContain(label)
    }
    expect(html).toContain('张三')
    expect(html).toContain('系统')
    expect(html).toContain('宿主 UID')
    expect(html).toContain('165530')
    expect(html).not.toContain('abc123')
    expect(html).toContain('原状态')
    expect(html).toContain('运行中')
    expect(html).toContain('新宿主 UID')
    expect(html).toContain('165531')
    expect(html).toContain('管理员重置')
    expect(html).toContain('启动失败：cgroup 不可用')
    // 不把原始事件 kind 直接当文案
    expect(html).not.toContain('>weird<')
  })

  it('回收/重置原因业务化（ADR-316～318）：idle/superseded/conversation_deleted/ttl/uid-migrate 等不显示英文代码', async () => {
    const reasons: RuntimeEventItem[] = [
      { at: '2026-12-16T01:00:00Z', kind: 'expire', detail: { prevState: 'running', reason: 'idle' } },
      { at: '2026-12-16T01:01:00Z', kind: 'expire', detail: { prevState: 'running', reason: 'superseded' } },
      { at: '2026-12-16T01:02:00Z', kind: 'expire', detail: { prevState: 'running', reason: 'conversation_deleted' } },
      { at: '2026-12-16T01:03:00Z', kind: 'expire', detail: { prevState: 'running', reason: 'ttl' } },
      { at: '2026-12-16T01:04:00Z', kind: 'reset', detail: { prevState: 'running', reason: 'uid-migrate' } },
      { at: '2026-12-16T01:05:00Z', kind: 'reset', detail: { prevState: 'stopped', reason: 'reuse-terminal' } },
      { at: '2026-12-16T01:06:00Z', kind: 'reset', detail: { prevState: 'running', reason: 'expired' } },
    ]
    const html = await renderHtml(<RuntimeEventTimeline events={reasons} userName={() => ''} />)
    for (const label of [
      '空闲超时自动回收',
      '同一员工有更近使用的沙箱，自动回收',
      '对话已删除，自动释放',
      '到达最长使用时长',
      '迁移到员工固定身份',
      '再次使用时重建',
      '过期后再次使用时重建',
    ]) {
      expect(html).toContain(label)
    }
    for (const code of ['>idle<', 'superseded', 'conversation_deleted', 'uid-migrate', 'reuse-terminal']) {
      expect(html).not.toContain(code)
    }
  })

  it('事件为空：给出简洁空说明', async () => {
    const html = await renderHtml(<RuntimeEventTimeline events={[]} userName={() => ''} />)
    expect(html).toContain('暂无事件')
  })

  it('运行时详情视图：用户/状态/占用/会话摘要 + 事件时间线', async () => {
    const detail = {
      ...runtime({ id: 'rt-run', state: 'running' }),
      events,
    }
    const html = await renderHtml(<RuntimeDetailView detail={detail} userName={() => '张三'} />)
    expect(html).toContain('data-zk="runtime-detail"')
    expect(html).toContain('张三')
    expect(html).toContain('运行中')
    expect(html).toContain('1.5 核')
    expect(html).toContain('1 GB 内存 · 2 GB 磁盘')
    expect(html).toContain('11111111')
    expect(html).toContain('事件时间线')
    expect(html).toContain('创建')
  })

  it('GC 结果：dryRun 显示「预计回收」，实际回收显示「已回收」', async () => {
    const dry = await renderHtml(<GcOutcome dryRun result={{ deleted: 3, freedBytes: 2048 }} />)
    expect(dry).toContain('data-zk="gc-result"')
    expect(dry).toContain('预计回收 3 项，释放 2 KB')
    const real = await renderHtml(<GcOutcome dryRun={false} result={{ deleted: 3, freedBytes: 2048 }} />)
    expect(real).toContain('已回收 3 项，释放 2 KB')
  })
})
