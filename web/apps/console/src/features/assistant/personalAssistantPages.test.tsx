import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  type AgentTaskDetail,
  type AgentTaskEvent,
  type AgentTaskItem,
  ApiError,
  type AppItemV2,
  type AssistantConversationItem,
  type AssistantFileItem,
  type AssistantFileList,
  createApiClient,
  WECHAT_KEY,
} from '@zeokeel/api-client'
import { ME_KEY, PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import { Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { APPS_QUERY_KEY } from '../../shared/apps.ts'
import { PREFERENCES_KEY } from '../../shared/preferences.ts'
import { renderHtml } from '../../shared/testing.tsx'
import { ASSISTANT_STATUS_KEY } from '../workbench/HomeSections.tsx'
import { AiShellLayout } from './AiShell.tsx'
import { LauncherPanel } from './AppLauncher.tsx'
import { AnswerCard } from './AssistantAnswerCard.tsx'
import { AttentionBar } from './AttentionBar.tsx'
import { CommandRuleSection } from './CommandRulePanel.tsx'
import { PersonalAssistantFilesPage } from './PersonalAssistantFilesPage.tsx'
import { PersonalAssistantPage } from './PersonalAssistantPage.tsx'
import { PersonalAssistantTaskPage } from './PersonalAssistantTaskPage.tsx'
import { ResumeErrorAlert } from './PersonalAssistantTaskParts.tsx'
import { PersonalAssistantTasksPage } from './PersonalAssistantTasksPage.tsx'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  initialConversationState,
  markQuestionAnswered,
  TASK_LIST_LIMIT,
  taskDetailKey,
  taskEventsKey,
  taskListKey,
} from './personalAssistant.ts'
import { AppsPanel } from './RailApps.tsx'
import { PendingEffects, StepGroup, ThreadEntries } from './ThreadView.tsx'
import { CONVERSATION_LIST_KEY } from './useAssistantThread.ts'
import { MY_RUNTIME_KEY, WorkspaceUsageView } from './WorkspaceUsageCard.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const task = (over: Partial<AgentTaskItem> = {}): AgentTaskItem => ({
  id: 't1',
  conversationId: 'c1',
  goal: '整理上季度合同并发给法务',
  state: 'done',
  origin: 'user_directive',
  createdAt: '2026-12-14T09:00:00Z',
  updatedAt: '2026-12-14T09:01:30Z',
  error: null,
  ...over,
})

const ev = (seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId: 't1',
  seq,
  at: `2026-12-14T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})

const detail = (over: Partial<AgentTaskDetail> = {}): AgentTaskDetail => ({
  ...task(),
  turns: [{ seq: 1, state: 'done', startedAt: '2026-12-14T09:00:00Z', endedAt: '2026-12-14T09:01:00Z' }],
  artifacts: [{ kind: 'file', name: 'contracts.xlsx', bytes: 2048, sha256: 'abcdef0123456789abcdef' }],
  egress: [{ host: 'api.example.com', bytesOut: 300, bytesIn: 110 }],
  ...over,
})

function withClient(node: React.ReactNode) {
  return <RendererProvider client={never}>{node}</RendererProvider>
}

function wrap(qc: QueryClient, node: React.ReactNode) {
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}

const crmApp = { key: 'crm', name: '客户关系管理', hasDraft: false, myAccess: { prod: true } } as unknown as AppItemV2

function seed(
  qc: QueryClient,
  opts: {
    conversations?: AssistantConversationItem[]
    listError?: unknown
    apps?: AppItemV2[]
    todo?: number
    bySource?: Record<string, number>
    byApp?: Record<string, number>
    prefs?: Record<string, unknown>
  } = {},
) {
  qc.setQueryData(APPS_QUERY_KEY, opts.apps ?? [])
  qc.setQueryData(ME_KEY, { id: 'u1', username: 'sales1', displayName: '张销售' })
  qc.setQueryData(['todo', 'count'], { open: opts.todo ?? 0, bySource: opts.bySource ?? {}, byApp: opts.byApp ?? {} })
  if (opts.prefs) qc.setQueryData(PREFERENCES_KEY, opts.prefs)
  qc.setQueryData(['manifest', 'crm'], {
    objects: {
      customer: { title: '客户', schema: { type: 'object', properties: {} } },
      opportunity: { title: '商机', schema: { type: 'object', properties: {} } },
    },
  })
}

async function renderMain(
  opts: {
    conversations?: AssistantConversationItem[]
    listError?: unknown
    lng?: string
    apps?: AppItemV2[]
    todo?: number
    bySource?: Record<string, number>
    byApp?: Record<string, number>
    prefs?: Record<string, unknown>
    caps?: string[]
    devices?: unknown
    abilities?: string[]
    /** 身份与助理状态已读到（默认是）：下一步、最近按顺序出现，需要它们都已定（ADR-441）。 */
    settled?: boolean
  } = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  if (opts.abilities) qc.setQueryData(PERMISSIONS_QUERY_KEY, { abilities: opts.abilities, apps: [] })
  else if (opts.settled !== false) qc.setQueryData(PERMISSIONS_QUERY_KEY, { abilities: [], apps: [] })
  if (opts.settled !== false) qc.setQueryData(ASSISTANT_STATUS_KEY, { configured: true })
  if (opts.listError === undefined) {
    qc.setQueryData(CONVERSATION_LIST_KEY, { items: opts.conversations ?? [] })
  } else {
    await qc.prefetchQuery({
      queryKey: CONVERSATION_LIST_KEY,
      queryFn: async () => {
        throw opts.listError
      },
      retry: false,
    })
  }
  seed(qc, opts)
  qc.setQueryData(['capabilities', ''], new Set(opts.caps ?? ['platform.assistant.personal.chat']))
  if (opts.devices) qc.setQueryData(['platform.browser.device.list'], opts.devices)
  return renderHtml(wrap(qc, <PersonalAssistantPage />), opts.lng ?? 'zh-CN', '/assistant')
}

async function renderShell(
  opts: {
    conversations?: AssistantConversationItem[]
    listError?: unknown
    lng?: string
    apps?: AppItemV2[]
    byApp?: Record<string, number>
    prefs?: Record<string, unknown>
    caps?: string[]
    devices?: unknown
    wechat?: unknown
    path?: string
    abilities?: string[]
  } = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  if (opts.abilities) qc.setQueryData(PERMISSIONS_QUERY_KEY, { abilities: opts.abilities, apps: [] })
  if (opts.wechat) qc.setQueryData(WECHAT_KEY, opts.wechat)
  if (opts.listError === undefined) {
    qc.setQueryData(CONVERSATION_LIST_KEY, { items: opts.conversations ?? [] })
  } else {
    await qc.prefetchQuery({
      queryKey: CONVERSATION_LIST_KEY,
      queryFn: async () => {
        throw opts.listError
      },
      retry: false,
    })
  }
  seed(qc, {
    apps: opts.apps ?? [crmApp],
    ...(opts.byApp ? { byApp: opts.byApp } : {}),
    ...(opts.prefs ? { prefs: opts.prefs } : {}),
  })
  qc.setQueryData(['capabilities', ''], new Set(opts.caps ?? ['platform.assistant.personal.chat']))
  if (opts.devices) qc.setQueryData(['platform.browser.device.list'], opts.devices)
  return renderHtml(wrap(qc, <AiShellLayout />), opts.lng ?? 'zh-CN', opts.path ?? '/assistant/c/c1')
}

const entries = (state: ConversationState) =>
  renderHtml(wrap(new QueryClient(), <ThreadEntries chat={state} onAnswered={() => {}} onRetry={() => {}} />))

function conversation(): ConversationState {
  let s = appendUserMessage(initialConversationState(), 't1', '帮我整理上季度合同并发给法务')
  const events: AgentTaskEvent[] = [
    ev(1, 'turn_started', { seq: 1 }),
    ev(2, 'assistant_message', { seq: 1, text: '我先查一下合同。' }),
    ev(3, 'tool_started', { callId: 'c1', title: '查询合同', sideEffect: false }),
    ev(4, 'tool_result', { callId: 'c1', ok: true }),
    ev(5, 'tool_started', { callId: 'c2', title: 'crm.customer.create', sideEffect: true }),
    ev(6, 'tool_result', { callId: 'c2', ok: false, pending: 'confirmation' }),
    ev(7, 'tool_started', { callId: 'c3', title: '向用户提问', sideEffect: false }),
    ev(8, 'tool_result', {
      callId: 'c3',
      ok: true,
      status: 'waiting_user',
      questions: [{ id: 'q1', text: '选哪个季度？', options: ['Q3', 'Q4'] }],
    }),
    ev(9, 'state_change', { to: 'waiting_user' }),
    ev(10, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'cf-1' } }),
  ]
  s = events.reduce(applyAgentEvent, s)
  return s
}

describe('/assistant：AI 首页（取消工作台后的首页，ADR-440、441）', () => {
  it('问候、大输入框、待办大数字条、下一步建议、最近；员工没有构建入口；不显示内部标识', async () => {
    const html = await renderMain({
      apps: [crmApp],
      todo: 4,
      bySource: { approval: 3, cc: 1 },
      prefs: {
        recent: [
          { app: 'crm', env: 'prod', object: 'customer', id: 'c1', title: '甲公司', at: '2026-12-14T08:00:00Z' },
        ],
      },
      caps: ['platform.assistant.personal.chat', 'platform.browser.device.list'],
      devices: { enabled: true, available: true, devices: [], extension: {} },
    })
    expect(html).toContain('data-zk="assistant-page"')
    expect(html).toContain('data-zk="assistant-empty"')
    expect(html).toContain('张销售')
    expect(html).toContain('今天想让我帮你做什么？')
    // 助理头像还没读到时先占好位置，读到后问候不被往下推（首屏布局偏移）
    expect(html).toContain('data-zk="agent-avatar-slot"')
    expect(html).toContain('data-variant="hero"')
    expect(html).toContain('data-zk="assistant-input"')
    expect(html).toContain('data-action="assistant-apps"')
    // 待办大数字条：分项、直达
    expect(html).toContain('data-zk="home-todo"')
    expect(html).toContain('待我审批')
    expect(html).toContain('href="/todo?source=approval"')
    // 下一步建议：还没有对话 → 试试助理；浏览器未连接 → 连接浏览器
    expect(html).toContain('data-step="tryAssistant"')
    expect(html).toContain('data-step="browser"')
    // 最近：文字列表
    expect(html).toContain('data-zk="home-recent"')
    expect(html).toContain('甲公司')
    // 员工没有 "对话 / 构建应用" 切换与构建入口（ADR-441）
    expect(html).not.toContain('data-zk="home-mode"')
    expect(html).not.toContain('构建应用')
    // 原首屏的示例、待处理胶囊、应用卡片墙、引导卡不再出现
    expect(html).not.toContain('data-action="assistant-example"')
    expect(html).not.toContain('data-zk="ai-pending"')
    expect(html).not.toContain('data-zk="ai-home-apps"')
    expect(html).not.toContain('data-zk="ai-onboarding"')
    expect(html).not.toContain('data-zk="assistant-context"')
    expect(html).not.toContain('data-zk="workspace-usage"')
    expect(html).not.toContain('data-zk="assistant-computer-hint"')
    // 可见文字（去掉属性值，链接地址里有对象名）不出现内部标识
    expect(html.replace(/"[^"]*"/g, '')).not.toMatch(/platform\.assistant|事件 #|未实现|customer|opportunity/)
  })

  it('身份与助理状态还没读到时不放下一步与最近（后到的区块只在下方展开）', async () => {
    const html = await renderMain({
      settled: false,
      prefs: {
        recent: [
          { app: 'crm', env: 'prod', object: 'customer', id: 'c1', title: '甲公司', at: '2026-12-14T08:00:00Z' },
        ],
      },
    })
    expect(html).toContain('data-zk="home-todo"')
    expect(html).not.toContain('data-zk="home-next"')
    expect(html).not.toContain('data-zk="home-recent"')
  })

  it('待办全为 0：一行轻提示；有对话后不再建议 "试试助理"', async () => {
    const html = await renderMain({
      conversations: [
        { id: 'c2', title: '周报', createdAt: '2026-12-14T08:00:00Z', updatedAt: '2026-12-14T08:01:00Z' },
      ],
    })
    expect(html).toContain('data-state="clear"')
    expect(html).toContain('没有待办，都处理完了')
    expect(html).not.toContain('data-step="tryAssistant"')
  })

  it('有构建权限：输入框上方 "对话 / 构建应用"', async () => {
    const html = await renderMain({ abilities: ['build', 'app.create'] })
    expect(html).toContain('data-zk="home-mode"')
    expect(html).toContain('构建应用')
  })

  it('英文文案', async () => {
    const en = await renderMain({ conversations: [], lng: 'en-US' })
    expect(en).toContain('What can I do for you today?')
    expect(en).not.toContain('今天想让我帮你做什么')
  })
})

const pagebarOf = (html: string) => /data-zk="shell-pagebar"[^>]*>(.*?)<main/s.exec(html)?.[1] ?? ''
const siderOf = (html: string) => /<aside[^>]*data-zk="app-sider"[^>]*>(.*?)<\/aside>/s.exec(html)?.[1] ?? ''

describe('AI 工作台外壳（ADR-220、287）', () => {
  it('统一外壳没有顶栏；会话历史按日期分组、当前项高亮带 "⋯" 菜单；搜索在上，头像、任务、通知在侧栏底部（ADR-351、424）', async () => {
    const html = await renderShell({
      conversations: [
        { id: 'c1', title: '整理上季度合同', createdAt: '2026-12-14T09:00:00Z', updatedAt: '2026-12-14T09:01:30Z' },
        {
          id: 'c2',
          title: '周报',
          createdAt: '2026-12-14T08:00:00Z',
          updatedAt: '2026-12-14T08:01:00Z',
          lastTask: { id: 't2', state: 'waiting_approval', goal: '把周报发给团队' },
        },
      ],
    })
    expect(html).toContain('data-zk="ai-shell"')
    expect(html).not.toContain('data-zk="console-shell"')
    expect(html).toContain('data-action="assistant-new-conversation"')
    expect((html.match(/data-zk="assistant-conversation-row"/g) ?? []).length).toBe(2)
    expect(html).toContain('data-zk="ai-history-group"')
    expect(html).toContain('href="/assistant/c/c1"')
    expect(html).toContain('aria-current="page"')
    // 重命名 / 删除收进行内 "⋯" 菜单（B8）；未结束的任务是标题前的小圆点，不是文字标签
    expect(html).toContain('data-action="assistant-conversation-more"')
    expect(html).toMatch(/class="zk-ai-live"[^>]*data-state="waiting_approval"[^>]*data-live="waiting"/)
    expect(html).toContain('整理上季度合同')
    // 没有顶部 header（ADR-424）：内容区顶部只有对话页的工具条（连接器、"本对话"，ADR-425、426），没有头像与铃铛
    expect(html).not.toMatch(/<header\b/)
    const bar = pagebarOf(html)
    expect(bar).toContain('data-zk="ai-topbar-slot"')
    expect(bar).not.toContain('data-action="task-center"')
    expect(bar).not.toContain('data-action="user-menu"')
    expect(html).not.toContain('data-action="ai-launcher"')
    // 侧栏：品牌区与收起；全局搜索（也搜对话，侧栏只有这一个搜索）；整行 "新对话"；两行小图标；"应用（N）" 一行；对话列表；底部（ADR-424）
    const rail = siderOf(html)
    expect(rail).toContain('data-zk="sidebar-brand"')
    expect(rail).not.toContain('data-action="assistant-search-toggle"')
    expect(rail).not.toContain('data-zk="assistant-search"')
    expect(rail.match(/role="searchbox"/g)).toHaveLength(1)
    expect(rail).toMatch(
      /<button[^>]*class="[^"]*ant-btn-block[^"]*"[^>]*data-action="assistant-new-conversation"|data-action="assistant-new-conversation"[^>]*class="[^"]*ant-btn-block/,
    )
    // 第一行：待办（带数量）、任务、定时、文件；第二行：技能、连接器、知识库、记忆（图标下短标签，完整名称作无障碍名称）
    const row1 = /data-zk="ai-rail-tools"(.*?)<\/ul>/s.exec(rail)?.[1] ?? ''
    expect([...row1.matchAll(/class="zk-ai-tile-label">([^<]+)</g)].map((m) => m[1])).toEqual([
      '待办',
      '任务',
      '定时',
      '文件',
    ])
    expect(row1).toMatch(/data-zk="ai-pending-pill"[^>]*aria-label="待办：1 件待我处理"/)
    expect(row1).toMatch(/data-zk="ai-pending-count"[^>]*>1</)
    expect(row1).toMatch(
      /aria-label="任务记录"[^>]*data-action="assistant-view-all"|data-action="assistant-view-all"[^>]*aria-label="任务记录"/,
    )
    expect(row1).toContain('data-action="assistant-routines-link"')
    expect(row1).toContain('data-action="assistant-files-link"')
    const row2 = /data-zk="ai-rail-personal"(.*?)<\/ul>/s.exec(rail)?.[1] ?? ''
    expect([...row2.matchAll(/class="zk-ai-tile-label">([^<]+)</g)].map((m) => m[1])).toEqual(['记忆'])
    // 不再有 "个性化" 折叠标题与单独的 "微信" 项
    expect(rail).not.toContain('ai-rail-personal-toggle')
    expect(rail).not.toContain('data-zk="ai-rail-wechat"')
    // "应用（N）" 一行，点开九宫格弹层
    expect(rail).toMatch(/data-action="ai-rail-apps-open"[^>]*>.*应用（1）/s)
    expect(rail).toContain('aria-haspopup="dialog"')
    // 常用应用（固定的在前，最多 3 个）直接列在 "应用（N）" 下面，不用点开弹层（ADR-488）
    expect(rail).toMatch(
      /data-zk="ai-rail-quick-app"[^>]*href="\/a\/crm"|href="\/a\/crm"[^>]*data-zk="ai-rail-quick-app"/,
    )
    expect(rail).toContain('data-action="assistant-settings-open"')
    // 侧栏底部：头像与个人菜单、任务、通知（图标加角标）
    const dock = /data-zk="sidebar-dock"(.*)$/s.exec(rail)?.[1] ?? ''
    expect(dock).toContain('data-action="user-menu"')
    expect(dock).toContain('data-action="task-center"')
    expect(dock).toContain('data-action="notification-bell"')
    expect(dock).not.toContain('data-zk="ai-pending-pill"')
    const order = [
      'sidebar-brand',
      'sidebar-search',
      'assistant-new-conversation',
      'ai-pending-pill',
      'ai-rail-personal',
      'ai-rail-apps-open',
      'assistant-conversation-list',
      'assistant-settings-open',
      'sidebar-dock',
    ].map((k) => rail.indexOf(k))
    expect(order.every((i) => i >= 0)).toBe(true)
    expect(order).toEqual([...order].sort((x, y) => x - y))
  })

  it('管理后台：侧栏换成管理分组导航，顶部 "返回 AI"；底部 "管理后台" 入口高亮；不是对话页时没有页面工具条（ADR-424）', async () => {
    const html = await renderShell({ path: '/admin/users', abilities: ['admin.users', 'admin.ai'] })
    const side = siderOf(html)
    expect(side).toContain('data-action="back-to-ai"')
    expect(side).toContain('data-zk="admin-nav"')
    expect(side).toContain('href="/admin/users"')
    expect(side).not.toContain('data-action="assistant-new-conversation"')
    expect(side).toMatch(/data-action="admin-entry"[^>]*aria-current="page"/)
    expect(html).not.toContain('data-zk="shell-pagebar"')
  })

  it('没有管理项的员工：底部没有 "管理后台" 入口；不能用个人助理时侧栏是我的应用等主导航', async () => {
    const staff = await renderShell({ abilities: [] })
    expect(siderOf(staff)).not.toContain('data-action="admin-entry"')
    expect(siderOf(staff)).toContain('data-action="assistant-new-conversation"')
    const portal = await renderShell({ path: '/apps', abilities: [], caps: [] })
    expect(siderOf(portal)).not.toContain('data-action="assistant-new-conversation"')
    expect(siderOf(portal)).toContain('href="/apps"')
    expect(siderOf(portal)).not.toContain('data-action="task-center"')
  })

  it('对话按 今天 / 昨天 / 更早 分组（ADR-424）', async () => {
    const now = Date.now()
    const at = (days: number) => new Date(now - days * 86_400_000).toISOString()
    const html = await renderShell({
      conversations: [
        { id: 'c1', title: '今天的', createdAt: at(0), updatedAt: at(0) },
        { id: 'c2', title: '上周的', createdAt: at(5), updatedAt: at(5) },
        { id: 'c3', title: '上月的', createdAt: at(40), updatedAt: at(40) },
      ],
    })
    const groups = [...html.matchAll(/data-zk="ai-history-group" data-group="([a-z]+)"/g)].map((m) => m[1])
    expect(groups).toEqual(['today', 'earlier'])
    expect(html).not.toContain('7 天内')
  })

  it('当前页的图标高亮（aria-current），技能等按权限显示', async () => {
    const html = await renderShell({
      path: '/assistant/skills',
      caps: ['platform.kb.list', 'platform.connector.mine'],
    })
    const row2 = /data-zk="ai-rail-personal"(.*?)<\/ul>/s.exec(html)?.[1] ?? ''
    expect([...row2.matchAll(/class="zk-ai-tile-label">([^<]+)</g)].map((m) => m[1])).toEqual([
      '连接器',
      '知识库',
      '记忆',
    ])
    const tasks = await renderShell({ path: '/assistant/tasks/t9' })
    expect(tasks).toMatch(/aria-current="page"[^>]*data-nav="tasks"|data-nav="tasks"[^>]*aria-current="page"/)
  })

  it('应用弹层（九宫格）：固定在前、全部列出、待办数、固定按钮、搜索框与 "全部应用"、新建应用、模板库（ADR-424）', async () => {
    const mk = (key: string, name: string) =>
      ({ key, name, hasDraft: false, myAccess: { prod: true } }) as unknown as AppItemV2
    const apps = [
      mk('a1', '一'),
      mk('a2', '二'),
      mk('a3', '三'),
      mk('a4', '四'),
      mk('a5', '五'),
      mk('a6', '六'),
      mk('a7', '七'),
    ]
    const qc = new QueryClient()
    seed(qc, { apps, byApp: { a2: 4 }, prefs: { 'assistant.pinnedApps': ['a7'] } })
    const html = await renderHtml(wrap(qc, <AppsPanel />))
    const tiles = [...html.matchAll(/data-zk="ai-rail-app"[^>]*data-app="([a-z0-9]+)"/g)].map((m) => m[1])
    expect(tiles[0]).toBe('a7')
    expect(tiles).toHaveLength(7)
    expect(html).toContain('href="/a/a1"')
    expect(html).toContain('data-action="ai-rail-apps-search"')
    expect(html).toMatch(/aria-pressed="true" aria-label="取消固定「七」"[^>]*data-action="ai-rail-app-pin"/)
    expect(html).toMatch(/data-zk="ai-rail-app-count"[^>]*>4</)
    // 底部 "全部应用"（我的应用页；工作台已取消，ADR-424）；员工没有新建应用、模板库
    expect(html).toMatch(
      /<a[^>]*(href="\/apps"[^>]*data-action="ai-launcher-classic"|data-action="ai-launcher-classic"[^>]*href="\/apps")[^>]*>.*全部应用/s,
    )
    expect(html).not.toContain('data-action="ai-apps-new"')
    expect(html).not.toContain('data-action="ai-apps-templates"')
    const builder = new QueryClient()
    seed(builder, { apps })
    builder.setQueryData(PERMISSIONS_QUERY_KEY, { abilities: ['build', 'app.create'], apps: [] })
    const b = await renderHtml(wrap(builder, <AppsPanel />))
    expect(b).toMatch(/href="\/new"[^>]*data-action="ai-apps-new"|data-action="ai-apps-new"[^>]*href="\/new"/)
    expect(b).toMatch(
      /href="\/templates"[^>]*data-action="ai-apps-templates"|data-action="ai-apps-templates"[^>]*href="\/templates"/,
    )
    const none = new QueryClient()
    seed(none, { apps: [] })
    expect(await renderHtml(wrap(none, <AppsPanel />))).toContain('还没有可以打开的应用')
  })

  it('侧栏浏览器连接状态：已连接 / 未连接；没有权限时不显示', async () => {
    const list = (online: boolean) => ({
      enabled: true,
      available: true,
      devices: online
        ? [{ id: 'd1', name: 'Windows', browser: 'chrome', online: true, createdAt: '2026-12-14T08:00:00Z' }]
        : [],
      extension: {},
    })
    const on = await renderShell({ caps: ['platform.browser.device.list'], devices: list(true) })
    expect(on).toMatch(/data-zk="ai-rail-browser"[^>]*data-state="online"/)
    expect(on).toContain('浏览器已连接')
    const off = await renderShell({ caps: ['platform.browser.device.list'], devices: list(false) })
    expect(off).toMatch(/data-zk="ai-rail-browser"[^>]*data-state="offline"/)
    expect(off).toContain('连接浏览器')
    const hidden = await renderShell({ caps: [] })
    expect(hidden).not.toContain('data-zk="ai-rail-browser"')
  })

  it('侧栏不再单独显示 "微信"：微信在 "连接器" 里（ADR-424）', async () => {
    const html = await renderShell({ wechat: { available: true, binding: { status: 'active', notify: true } } })
    expect(html).not.toContain('data-zk="ai-rail-wechat"')
    expect(html).not.toContain('已绑定')
  })

  it('应用网格（新手引导 "打开应用" 弹出）：应用 + 全部应用', async () => {
    const qc = new QueryClient()
    seed(qc, { apps: [crmApp], todo: 3 })
    const html = await renderHtml(wrap(qc, <LauncherPanel />))
    expect(html).toContain('data-zk="ai-launcher-app"')
    expect(html).toContain('href="/a/crm"')
    expect(html).toContain('href="/apps"')
  })

  it('对话列表空态与读取失败：外壳仍可用', async () => {
    const empty = await renderShell({ conversations: [] })
    expect(empty).toContain('还没有对话')
    expect(empty).toContain('data-action="assistant-new-conversation"')
    const failed = await renderShell({
      listError: new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true }),
    })
    expect(failed).toContain('data-state="error"')
    expect(failed).toContain('data-action="retry"')
  })

  it('英文文案', async () => {
    const en = await renderShell({ conversations: [], lng: 'en-US' })
    expect(en).toContain('New chat')
    expect(en).not.toContain('新对话')
  })
})

describe('粘贴来源（pastedFrom）轻提示', () => {
  it('粘贴轮次的用户消息展示提示；纯键盘消息不展示', async () => {
    const pastedHtml = await entries(appendUserMessage(initialConversationState(), 't1', '粘贴的外部内容', true))
    expect(pastedHtml).toContain('data-zk="chat-user-pasted"')
    const keyboardHtml = await entries(appendUserMessage(initialConversationState(), 't1', '纯键盘输入'))
    expect(keyboardHtml).toContain('纯键盘输入')
    expect(keyboardHtml).not.toContain('chat-user-pasted')
  })

  it('带页面上下文的消息在气泡下注明来源', async () => {
    const html = await entries(
      appendUserMessage(initialConversationState(), 't1', '这几条怎么跟进', false, '商机 · 已选 3 条'),
    )
    expect(html).toContain('data-zk="chat-user-context"')
    expect(html).toContain('商机 · 已选 3 条')
  })
})

describe('外部服务未授权的步骤：直达 "去授权"（ADR-236）', () => {
  it('折叠与展开时都给出去授权链接', async () => {
    const step = {
      id: 'tool:t1:c1',
      kind: 'tool' as const,
      taskId: 't1',
      callId: 'c1',
      title: '查询工单',
      toolStatus: 'error' as const,
      connectUrl: '/me/connections?connect=s1',
    }
    for (const open of [false, true]) {
      const html = await renderHtml(wrap(new QueryClient(), <StepGroup steps={[step]} defaultOpen={open} />))
      expect(html).toContain('data-action="assistant-go-connect"')
      expect(html).toContain('href="/me/connections?connect=s1"')
      expect(html).toContain('去授权')
    }
  })
})

describe('对话条目（ThreadEntries）：步骤、回答卡、内嵌处理', () => {
  it('用户/助理文本、步骤（业务标题、状态、写操作标记，不暴露能力 ID）、回答卡', async () => {
    const html = await entries(conversation())
    expect(html).toContain('data-zk="chat-entries"')
    expect(html).toContain('帮我整理上季度合同并发给法务')
    expect(html).toContain('我先查一下合同。')
    // 处理过程默认折叠为一行（ADR-224、367）：有待确认的步骤 → "等你处理 · 已执行 3 步"
    expect((html.match(/data-zk="chat-process"/g) ?? []).length).toBe(1)
    expect(html).toContain('data-steps="3"')
    expect(html).toContain('等你处理 · 已执行 3 步')
    expect(html).not.toContain('data-zk="chat-tool"')
    expect(html).not.toContain('crm.customer.create')
    // 展开后逐条：业务标题与状态
    const toolEntries = conversation().entries.filter((e) => e.kind === 'tool')
    const open = await renderHtml(wrap(new QueryClient(), <StepGroup steps={toolEntries} defaultOpen />))
    expect((open.match(/data-zk="chat-tool"/g) ?? []).length).toBe(3)
    expect(open).toContain('查询合同')
    expect(open).toContain('data-status="ok"')
    expect(open).toContain('data-status="pending"')
    expect(open).not.toContain('crm.customer.create')
    expect(html).toContain('data-zk="answer-card"')
    expect(html).toContain('选哪个季度？')
    expect(html).toContain('data-action="answer-submit"')
  })

  it('等待审批：卡片说明并链接到待办（可点击，不是"请到 X 处理"）', async () => {
    const s = [ev(11, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'approval', id: 'ap-1' } })].reduce(
      applyAgentEvent,
      appendUserMessage(initialConversationState(), 't1', '提交报销'),
    )
    const html = await entries(s)
    expect(html).toContain('data-zk="assistant-approval-card"')
    expect(html).toContain('href="/todo"')
    expect(html).not.toContain('请到')
  })

  it('等待确认处理后收起为一行"已处理"', async () => {
    const s = [
      ev(10, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'cf-1' } }),
      ev(11, 'state_change', { to: 'running' }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '新建客户'))
    const html = await entries(s)
    expect(html).toContain('data-zk="assistant-waiting-resolved"')
    expect(html).not.toContain('data-zk="assistant-confirm-card"')
  })

  it('对外发送（connector_send）的确认处理后不收起：保留结果卡，可看逐项结果与重试失败的（ADR-406）', async () => {
    const s = [
      ev(9, 'tool_started', { callId: 's1', capabilityId: 'connector_send', title: '通过飞书发送' }),
      ev(10, 'tool_result', {
        callId: 's1',
        capabilityId: 'connector_send',
        ok: true,
        pending: 'confirmation',
        confirmationId: 'cf-9',
      }),
      ev(11, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'cf-9' } }),
      ev(12, 'state_change', { to: 'running' }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '通知大家评审改期'))
    const html = await entries(s)
    expect(html).toContain('data-zk="assistant-batch-outcome"')
    expect(html).toContain('href="/confirm/cf-9"')
    expect(html).not.toContain('data-zk="assistant-waiting-resolved"')
  })

  it('思考中就被停止：处理过程之外仍显示 "已停止"（U5）', async () => {
    const s = [
      ev(10, 'state_change', { to: 'running' }),
      ev(11, 'assistant_thinking_delta', { seq: 1, text: 'Let me think.' }),
      ev(12, 'state_change', { to: 'cancelled' }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '写长报告'))
    const html = await entries(s)
    expect(html).toContain('data-zk="chat-process"')
    expect(html).toContain('data-zk="chat-stopped"')
  })

  it('B6（ADR-368）：等待确认时被停止，卡片收起为 "没有处理，这件事已停止"，不说 "助理继续中"', async () => {
    const s = [
      ev(10, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'cf-1' } }),
      ev(11, 'state_change', { to: 'cancelled' }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '新建客户'))
    const html = await entries(s)
    expect(html).toContain('data-abandoned="true"')
    expect(html).toContain('没有处理，这件事已停止')
    expect(html).not.toContain('助理继续中')
  })

  it('失败：业务原因 + 重试；阻塞：一张卡（原因 + 继续 / 停止 / 详情）；取消', async () => {
    const f = [
      ev(11, 'state_change', {
        to: 'failed',
        error: { reason: 'budget_exhausted', message: '任务预算已用尽：模型 token 用量超过上限' },
      }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '整理合同'))
    const htmlFailed = await entries(f)
    expect(htmlFailed).toContain('data-zk="assistant-failed-card"')
    expect(htmlFailed).toContain('任务预算已用尽')
    expect(htmlFailed).toContain('data-action="assistant-retry"')

    const blocked = [ev(11, 'state_change', { to: 'blocked', error: { reason: 'incomplete_effect' } })].reduce(
      applyAgentEvent,
      appendUserMessage(initialConversationState(), 't1', '整理合同'),
    )
    const htmlBlocked = await entries(blocked)
    expect((htmlBlocked.match(/data-zk="assistant-blocked-card"/g) ?? []).length).toBe(1)
    expect(htmlBlocked).toContain('data-action="assistant-blocked-resume"')
    expect(htmlBlocked).toContain('data-action="assistant-blocked-stop"')
    expect(htmlBlocked).toContain('href="/assistant/tasks/t1"')
    expect(htmlBlocked).not.toContain('副作用')

    const cancelled = [ev(11, 'state_change', { to: 'cancelled' })].reduce(
      applyAgentEvent,
      appendUserMessage(initialConversationState(), 't1', '整理合同'),
    )
    expect(await entries(cancelled)).toContain('data-code="cancelled"')
  })

  it('达到单次任务上限（ADR-308）：业务说明 + 一键继续，不出现 token 等术语', async () => {
    const msg =
      '这个任务步骤较多，已达到单次任务的上限。上面是目前的进展，点“继续”可以接着完成；如需调整上限请联系管理员。'
    const s = [
      ev(10, 'assistant_message', { seq: 3, text: '目前查到 2 位客户，还没核对联系方式。' }),
      ev(11, 'state_change', { to: 'blocked', error: { reason: 'budget_exhausted', message: msg } }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '整理客户'))
    const html = await entries(s)
    expect(html).toContain('data-zk="assistant-budget-card"')
    expect(html).toContain('上面是目前的进展')
    expect(html).toContain('data-action="assistant-budget-continue"')
    expect(html).not.toContain('data-zk="assistant-blocked-card"')
    expect(html.toLowerCase()).not.toContain('token')
  })

  it('逐字输出显示光标；对象类步骤完成后给出应用去处', async () => {
    const s = [
      ev(1, 'tool_started', {
        callId: 'c1',
        capabilityId: 'crm.opportunity.list',
        title: '查询商机',
        sideEffect: false,
      }),
      ev(2, 'tool_result', { callId: 'c1', capabilityId: 'crm.opportunity.list', ok: true }),
      ev(3, 'assistant_delta', { turnSeq: 1, delta: '找到 3 条' }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '看看商机'))
    const html = await entries(s)
    expect(html).toContain('data-zk="chat-assistant-caret"')
    expect(html).toContain('找到 3 条')
    expect(html).toContain('data-action="assistant-open-target"')
    expect(html).toContain('href="/a/crm/objects/opportunity"')
  })

  it('任务 done：优先 result.summary；已回答问题折叠为摘要', async () => {
    const doneWithSummary = [
      ev(11, 'state_change', { to: 'done', result: { summary: '已整理并发送给法务（共 12 份合同）。' } }),
    ].reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', '整理合同'))
    const html = await entries(doneWithSummary)
    expect(html).toContain('data-zk="chat-result"')
    expect(html).toContain('已整理并发送给法务（共 12 份合同）。')

    const conv = conversation()
    const q = conv.entries.find((e) => e.kind === 'question')
    const answered = markQuestionAnswered(conv, q?.id ?? '', 'Q4')
    const htmlAnswered = await entries(answered)
    expect(htmlAnswered).toContain('data-answered="true"')
    expect(htmlAnswered).not.toContain('data-action="answer-submit"')
  })
})

describe('AnswerCard：已答折叠与多选/单选渲染', () => {
  it('已答：折叠为回答摘要、不渲染表单与主按钮', async () => {
    const html = await renderHtml(
      withClient(
        <AnswerCard
          taskId="t1"
          questions={[{ id: 'q1', text: '选哪个季度？', options: ['Q3', 'Q4'] }]}
          answered
          answerSummary="Q4"
        />,
      ),
    )
    expect(html).toContain('data-zk="answer-card"')
    expect(html).toContain('data-answered="true"')
    expect(html).toContain('已回答')
    expect(html).toContain('你的回答')
    expect(html).toContain('Q4')
    expect(html).not.toContain('data-action="answer-submit"')
    expect(html).not.toContain('Q3')
  })

  it('未答多选：展示选项与自填输入、提交主按钮', async () => {
    const html = await renderHtml(
      withClient(
        <AnswerCard
          taskId="t1"
          questions={[
            { id: 'q1', text: '发给谁？', options: ['法务', '财务'], multiple: true },
            { id: 'q2', text: '补充说明' },
          ]}
        />,
      ),
    )
    expect(html).toContain('助理需要你的回答')
    expect(html).toContain('可多选')
    expect(html).toContain('法务')
    expect(html).toContain('财务')
    expect(html).toContain('补充说明')
    expect(html).toContain('data-action="answer-submit"')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
  })
})

async function renderTasks(opts: { items?: AgentTaskItem[]; nextCursor?: string; error?: unknown; lng?: string } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  if (opts.error === undefined) {
    qc.setQueryData(taskListKey(TASK_LIST_LIMIT), {
      pages: [{ items: opts.items ?? [], ...(opts.nextCursor ? { nextCursor: opts.nextCursor } : {}) }],
      pageParams: [undefined],
    })
  } else {
    await qc.prefetchQuery({
      queryKey: taskListKey(TASK_LIST_LIMIT),
      queryFn: async () => {
        throw opts.error
      },
      retry: false,
    })
  }
  return renderHtml(wrap(qc, <PersonalAssistantTasksPage />), opts.lng ?? 'zh-CN', '/assistant/tasks')
}

describe('/assistant/tasks：任务列表', () => {
  it('列表：目标（正文色）、状态、更新时间、查看详情外露/取消进更多、加载更多；没有多余主按钮，主操作是状态筛选（B9、P14）', async () => {
    const html = await renderTasks({
      items: [task(), task({ id: 't2', goal: '把周报发给团队', state: 'running', origin: 'autonomous' })],
      nextCursor: 'c2',
    })
    expect(html).toContain('任务')
    expect(html).toContain('整理上季度合同并发给法务')
    expect(html).toContain('把周报发给团队')
    expect((html.match(/data-action="task-open-link"/g) ?? []).length).toBe(2)
    expect(html).toContain('已完成')
    expect(html).toContain('运行中')
    // "含外部内容" 是标题旁的小徽标（只标在这类任务上），不再占一列、不再有整条提示
    expect((html.match(/data-zk="task-origin"/g) ?? []).length).toBe(1)
    expect(html).toContain('含外部内容')
    expect(html).not.toContain('本人指令')
    expect(html).not.toContain('data-zk="tasks-origin-hint"')
    expect((html.match(/data-action="task-detail"/g) ?? []).length).toBe(2)
    // 仅非终态任务有「取消任务」（在更多菜单，不直接外露）
    expect((html.match(/data-action="row-more"/g) ?? []).length).toBe(1)
    expect(html).not.toContain('data-action="task-cancel"')
    expect(html).toContain('data-action="tasks-load-more"')
    // B9：已经在工作台里，不再有 "去助理工作台" 主按钮；页头是状态筛选
    expect(html).not.toContain('data-action="tasks-go-assistant"')
    expect(html).not.toContain('去助理工作台')
    expect(html).toContain('data-zk="tasks-filter"')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(0)
  })

  it('空态/错误/加载：空态文字链不重复主按钮；错误 ErrorState+重试；加载骨架屏', async () => {
    const empty = await renderTasks({ items: [] })
    expect(empty).toContain('还没有任务')
    expect(empty).toContain('data-action="tasks-empty-go"')
    expect(empty).not.toContain('去助理工作台')
    expect((empty.match(/ant-btn-primary/g) ?? []).length).toBe(1)
    expect(empty).not.toContain('data-action="tasks-load-more"')

    const err = await renderTasks({
      error: new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true }),
    })
    expect(err).toContain('data-state="error"')
    expect(err).toContain('data-action="retry"')
    expect(err).not.toContain('还没有任务')

    const qc = new QueryClient()
    const loading = await renderHtml(wrap(qc, <PersonalAssistantTasksPage />), 'zh-CN', '/assistant/tasks')
    expect(loading).toContain('ant-skeleton')
  })
})

async function renderTask(
  opts: {
    detail?: AgentTaskDetail
    events?: AgentTaskEvent[]
    detailError?: unknown
    eventsError?: unknown
    lng?: string
  } = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  if (opts.detailError === undefined) qc.setQueryData(taskDetailKey('t1'), opts.detail ?? detail())
  else {
    await qc.prefetchQuery({
      queryKey: taskDetailKey('t1'),
      queryFn: async () => {
        throw opts.detailError
      },
      retry: false,
    })
  }
  if (opts.eventsError === undefined) {
    qc.setQueryData(taskEventsKey('t1'), { taskId: 't1', state: 'done', lastSeq: 0, events: opts.events ?? [] })
  } else {
    await qc.prefetchQuery({
      queryKey: taskEventsKey('t1'),
      queryFn: async () => {
        throw opts.eventsError
      },
      retry: false,
    })
  }
  return renderHtml(
    wrap(
      qc,
      <Routes>
        <Route path="/assistant/tasks/:taskId" element={<PersonalAssistantTaskPage />} />
      </Routes>,
    ),
    opts.lng ?? 'zh-CN',
    '/assistant/tasks/t1',
  )
}

describe('/assistant/tasks/:taskId：任务详情深链', () => {
  it('done 任务：头部（目标/状态/耗时/回合数）→ 时间线（业务动作）→ 产出物 → 折叠技术详情；无取消按钮', async () => {
    const html = await renderTask({
      detail: detail(),
      events: [
        ev(1, 'turn_started', { seq: 1 }),
        ev(2, 'assistant_message', { text: '我先查一下。' }),
        ev(3, 'tool_started', { callId: 'c1', title: '查询合同' }),
        ev(4, 'tool_result', { callId: 'c1', ok: true }),
        ev(5, 'state_change', { to: 'done' }),
      ],
    })
    expect(html).toContain('任务详情')
    expect(html).toContain('整理上季度合同并发给法务')
    expect(html).toContain('已完成')
    expect(html).toContain('data-zk="task-duration"')
    expect(html).toContain('1.5 分钟')
    expect(html).toContain('data-zk="task-turn-count"')
    expect(html).toContain('data-zk="task-timeline"')
    // 业务化时间线（ADR-330）：助理回复原文 + 步骤业务标题；页头为模型回合与执行步骤（B3）
    expect(html).not.toContain('第 1 轮')
    expect(html).toContain('我先查一下。')
    expect(html).toContain('查询合同')
    expect(html).toContain('data-zk="task-step-count"')
    expect(html).toContain('data-zk="task-artifacts"')
    expect(html).toContain('contracts.xlsx')
    expect(html).toContain('2 KB')
    expect(html).not.toContain('文件能力待接入')
    expect(html).not.toContain('abcdef0123')
    expect(html).toContain('data-zk="task-technical"')
    expect(html).toContain('api.example.com')
    expect(html).toContain('data-action="task-back"')
    expect(html).not.toContain('data-action="task-cancel"')
    expect(html).not.toContain('data-zk="task-waiting"')
    // 非 blocked 不显示「继续任务」
    expect(html).not.toContain('data-zk="task-resume"')
    expect(html).not.toContain('data-action="task-resume"')
    expect(html).not.toContain('data-zk="task-incomplete-effect"')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(0)
  })

  it('waiting_user：提示等待回答 + 回答卡（问题/选项/提交主按钮）+ 可取消', async () => {
    const html = await renderTask({
      detail: detail({
        state: 'waiting_user',
        turns: [{ seq: 1, state: 'streaming', startedAt: '2026-12-14T09:00:00Z' }],
      }),
      events: [
        ev(1, 'tool_result', {
          callId: 'c1',
          ok: true,
          status: 'waiting_user',
          questions: [{ id: 'q1', text: '选哪个季度？', options: ['Q3', 'Q4'] }],
        }),
        ev(2, 'state_change', { to: 'waiting_user' }),
      ],
    })
    expect(html).toContain('data-zk="task-waiting-user"')
    expect(html).toContain('data-zk="answer-card"')
    expect(html).toContain('选哪个季度？')
    expect(html).toContain('Q3')
    expect(html).toContain('data-action="answer-submit"')
    expect(html).toContain('data-action="task-cancel"')
    expect(html).not.toContain('data-zk="task-waiting"')
    expect(html).not.toContain('data-zk="task-resume"')
    expect(html).not.toContain('data-action="task-resume"')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
  })

  it('waiting_approval：只提示等待确认/审批（含等待类型）并指向确认页/审批中心；无回答卡', async () => {
    const html = await renderTask({
      detail: detail({ state: 'waiting_approval', turns: [] }),
      events: [
        ev(1, 'tool_result', { callId: 'c1', ok: false, pending: 'approval' }),
        ev(2, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'approval', id: 'ap-1' } }),
      ],
    })
    expect(html).toContain('data-zk="task-waiting"')
    expect(html).toContain('data-type="approval"')
    expect(html).toContain('data-action="task-go-todo"')
    expect(html).not.toContain('请到')
    expect(html).not.toContain('data-zk="answer-card"')
    expect(html).toContain('data-action="task-cancel"')
    expect(html).not.toContain('data-zk="task-resume"')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(0)
  })

  it('事件读取失败：时间线用回合摘要兜底并提示；失败/阻塞给出业务原因', async () => {
    const html = await renderTask({
      detail: detail({
        state: 'blocked',
        error: { reason: 'incomplete_effect', message: '存在未记录的副作用' },
        turns: [
          { seq: 1, state: 'done', startedAt: '2026-12-14T09:00:00Z' },
          { seq: 2, state: 'failed', startedAt: '2026-12-14T09:01:00Z' },
        ],
        artifacts: null,
        egress: [],
      }),
      eventsError: new ApiError(503, { code: 'unavailable', message: '事件暂不可用', retryable: true }),
    })
    // 阻塞只有一张卡（不再叠加错误 / 阻塞 / 未确认副作用三条提示）
    expect((html.match(/data-zk="task-blocked"/g) ?? []).length).toBe(1)
    expect(html).not.toContain('data-zk="task-error"')
    expect(html).not.toContain('data-zk="task-incomplete-effect"')
    expect(html).toContain('存在未记录的副作用')
    expect(html).toContain('data-zk="task-timeline-fallback"')
    expect(html).toContain('完成一个步骤')
    expect(html).toContain('一个步骤没有完成')
    expect(html).toContain('还没有产出物')
    expect(html).toContain('data-action="task-cancel"')
    // blocked：显示「继续任务」（二次确认 + 可见提示），incomplete_effect 加强提示；唯一主按钮为继续任务
    expect(html).toContain('data-zk="task-resume"')
    expect(html).toContain('data-action="task-resume"')
    expect(html).toContain('继续任务')
    expect(html).toContain('data-zk="task-resume-hint"')
    expect(html).toContain('data-reason="incomplete_effect"')
    expect(html).toContain('有一步需要你核对')
    expect(html).not.toMatch(/幂等|安全重放/)
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
  })

  it('blocked 但非 incomplete_effect：仍可继续任务，但不显示「未确认副作用」加强提示', async () => {
    const html = await renderTask({
      detail: detail({
        state: 'blocked',
        error: { reason: 'timeout' },
        turns: [],
        artifacts: null,
        egress: [],
      }),
      events: [],
    })
    expect(html).toContain('data-zk="task-blocked"')
    expect(html).toContain('任务等待或执行超时')
    expect(html).toContain('data-action="task-resume"')
    expect(html).toContain('data-reason="timeout"')
    expect(html).not.toContain('有一步需要你核对')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
  })

  it('继续任务失败提示：conflict 展示后端业务 message + 可取消重新发起提示；其他错误按 errorText 归类', async () => {
    const conflict = await renderHtml(
      withClient(
        <ResumeErrorAlert
          error={{
            kind: 'conflict',
            backendMessage: '第 1 回合有副作用但结果未记录，不能确认继续；请先确认执行结果或取消任务',
          }}
        />,
      ),
    )
    expect(conflict).toContain('data-zk="resume-error"')
    expect(conflict).toContain('data-kind="conflict"')
    expect(conflict).toContain('无法继续该任务')
    expect(conflict).toContain('第 1 回合有副作用但结果未记录，不能确认继续；请先确认执行结果或取消任务')
    expect(conflict).toContain('可以停止这件事后重新交代')
    expect(conflict).not.toContain('data-action="task-resume"')
    // conflict 无后端消息时只显示提示
    const conflictNoMsg = await renderHtml(withClient(<ResumeErrorAlert error={{ kind: 'conflict' }} />))
    expect(conflictNoMsg).toContain('data-kind="conflict"')
    expect(conflictNoMsg).toContain('可以停止这件事后重新交代')
    expect(conflictNoMsg).not.toContain('resume-conflict-message')
    // 其他错误走 errorText（not_found 展示后端业务消息）
    const other = await renderHtml(
      withClient(
        <ResumeErrorAlert
          error={{
            kind: 'other',
            error: new ApiError(404, { code: 'not_found', message: '任务不存在', retryable: false }),
          }}
        />,
      ),
    )
    expect(other).toContain('data-kind="other"')
    expect(other).toContain('继续任务失败')
    expect(other).toContain('任务不存在')
  })

  it('不存在/无权：业务化空态 + 返回任务列表；不显示任务内容', async () => {
    const html = await renderTask({
      detailError: new ApiError(404, { code: 'not_found', message: '任务不存在', retryable: false }),
    })
    expect(html).toContain('任务不存在或无权查看')
    expect(html).toContain('data-action="task-back-to-list"')
    expect(html).not.toContain('data-zk="task-detail"')
    expect(html).not.toContain('data-zk="task-timeline"')
    expect(html).not.toContain('data-action="task-cancel"')
  })

  it('加载中：骨架屏 + 返回按钮；英文文案', async () => {
    const qc = new QueryClient()
    const loading = await renderHtml(
      wrap(
        qc,
        <Routes>
          <Route path="/assistant/tasks/:taskId" element={<PersonalAssistantTaskPage />} />
        </Routes>,
      ),
      'zh-CN',
      '/assistant/tasks/t1',
    )
    expect(loading).toContain('ant-skeleton')
    expect(loading).toContain('任务详情')
    expect(loading).toContain('data-action="task-back"')
    const en = await renderTask({
      detail: detail({
        state: 'waiting_approval',
        turns: [],
        artifacts: null,
        egress: [],
        error: null,
      }),
      events: [],
      lng: 'en-US',
    })
    expect(en).toContain('Task details')
    expect(en).toContain('Artifacts')
    expect(en).toContain('Technical details')
  })
})

describe('/assistant/files：我的文件', () => {
  const file = (over: Partial<AssistantFileItem> = {}): AssistantFileItem => ({
    path: 'reports/销售周报.xlsx',
    name: '销售周报.xlsx',
    bytes: 4096,
    mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    modifiedAt: '2026-12-14T09:00:00Z',
    previewable: false,
    source: 'workspace',
    taskId: 't1',
    ...over,
  })
  const renderFiles = (data: AssistantFileList | undefined, lng = 'zh-CN', runtime?: unknown) => {
    const qc = new QueryClient()
    if (data) qc.setQueryData(['platform.assistant.file.list', 'all'], data)
    if (runtime) qc.setQueryData(MY_RUNTIME_KEY, runtime)
    return renderHtml(wrap(qc, <PersonalAssistantFilesPage />), lng, '/assistant/files')
  }

  it('工作区可用：上传主按钮、文件行（名称/路径/来源任务）、下载/预览/删除；不显示内部能力名', async () => {
    const html = await renderFiles({
      workspace: { available: true },
      items: [
        file(),
        file({ path: 'notes.txt', name: 'notes.txt', mime: 'text/plain', previewable: true, taskId: undefined }),
      ],
      truncated: false,
    })
    expect(html).toContain('我的文件')
    expect(html).toContain('data-action="files-upload"')
    expect((html.match(/data-zk="files-row"/g) ?? []).length).toBe(2)
    expect(html).toContain('销售周报.xlsx')
    expect(html).toContain('href="/assistant/tasks/t1"')
    expect((html.match(/data-action="files-download"/g) ?? []).length).toBe(2)
    // B11：点文件名打开预览；其余操作在每行固定的 "⋯" 菜单里（预览、历史版本、保存到记录、删除）
    expect((html.match(/data-action="files-open"/g) ?? []).length).toBe(2)
    expect((html.match(/data-action="files-more"/g) ?? []).length).toBe(2)
    expect(html).toContain('data-action="files-browse"')
    expect(html).not.toContain('platform.assistant')
    expect(html).not.toContain('data-zk="files-degraded"')
  })

  it('助理电脑未启用：降级说明，只列任务产出；不能上传/删除，应用附件仍可下载', async () => {
    const html = await renderFiles({
      workspace: { available: false, reason: 'runtime_disabled' },
      items: [
        file({ source: 'artifact' }),
        file({ path: '合同.pdf', name: '合同.pdf', source: 'artifact', appFile: { app: 'crm', fileId: 'f1' } }),
      ],
      truncated: false,
    })
    expect(html).toContain('data-zk="files-degraded"')
    expect(html).not.toContain('data-action="files-upload"')
    expect(html).not.toContain('data-action="files-delete"')
    expect((html.match(/data-action="files-download"/g) ?? []).length).toBe(1)
  })

  it('空态：去助理的文字链；英文文案', async () => {
    const html = await renderFiles({ workspace: { available: true }, items: [], truncated: false })
    expect(html).toContain('还没有文件')
    expect(html).toContain('data-action="files-go-assistant"')
    const en = await renderFiles({ workspace: { available: true }, items: [], truncated: false }, 'en-US')
    expect(en).toContain('My files')
    expect(en).not.toContain('我的文件')
  })

  it('空间用量：文件页显示已用 / 上限；已满时提示（文件页本身不再链接自己）；未启用用后端说明', async () => {
    const full = await renderFiles({ workspace: { available: true }, items: [], truncated: false }, 'zh-CN', {
      enabled: true,
      workspace: { usedMB: 1024, limitMB: 1024, full: true },
      runtimes: [],
    })
    expect(full).toContain('data-kind="full"')
    expect(full).toContain('已用 1 GB / 1 GB')
    expect(full).toContain('空间已满')
    expect(full).not.toContain('data-action="workspace-clean"')
    const off = await renderFiles(
      { workspace: { available: false, reason: 'runtime_disabled' }, items: [], truncated: false },
      'zh-CN',
      {
        enabled: false,
        reason: '管理员尚未开启助理运行环境',
        workspace: { usedMB: 0, limitMB: 0, full: false },
        runtimes: [],
      },
    )
    expect(off).toContain('管理员尚未开启助理运行环境')
  })

  it('工作台里空间已满：带去清理文件的入口', async () => {
    const html = await renderHtml(
      <WorkspaceUsageView usage={{ kind: 'full', usedMB: 10, limitMB: 10, percent: 100 }} />,
    )
    expect(html).toContain('href="/assistant/files"')
    expect(html).toContain('data-action="workspace-clean"')
  })

  it('文件页显示本人可用的 CPU 与内存（ADR-462）', async () => {
    const html = await renderHtml(
      <WorkspaceUsageView
        usage={{ kind: 'ok', usedMB: 10, limitMB: 4096, percent: 1, cpuCores: 1.5, memoryMB: 2048 }}
        filesLink={false}
      />,
    )
    expect(html).toContain('data-zk="runtime-limits-mine"')
    expect(html).toContain('每条命令最多可用 1.5 核 CPU、2 GB 内存')
  })
})

describe('运行时新能力（命令审批、外部内容提示、中断命令）', () => {
  it('命令审批：按钮式卡片——一句话原因、命令只显示一次、允许执行 / 本次对话内都允许 / 不执行，无表单字样', async () => {
    const html = await renderHtml(
      withClient(
        <AnswerCard
          taskId="t1"
          questions={[
            {
              id: 'approve_bash_ab',
              text: '命令访问过网络，内容可能来自外部网站，请确认后再继续。',
              options: ['允许执行', '本次对话内都允许', '不执行'],
              kind: 'command_approval',
              command: 'cd /mnt/workspace && ls -l sum.txt && cat sum.txt',
              reason: 'sandbox_output',
            },
          ]}
        />,
      ),
    )
    expect(html).toContain('data-zk="command-approval-card"')
    expect(html).toContain('助理想执行一条命令')
    expect(html).toContain('命令访问过网络，内容可能来自外部网站，请确认后再继续。')
    expect(html.split('cat sum.txt').length - 1).toBe(1)
    expect(html).toContain('data-action="command-allow"')
    expect(html).toContain('data-action="command-allow-session"')
    expect(html).toContain('data-action="command-deny"')
    expect(html).toContain('本次对话内都允许')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
    for (const word of ['单选', '提交回答', 'ant-radio', 'data-action="answer-submit"'])
      expect(html).not.toContain(word)
  })

  it('命令审批：旧任务只有两个选项时不显示 "本次对话内都允许"；没有原因时给通用说明', async () => {
    const html = await renderHtml(
      withClient(
        <AnswerCard
          taskId="t1"
          questions={[
            {
              id: 'approve_bash_cd',
              text: '',
              options: ['允许执行', '不执行'],
              kind: 'command_approval',
              command: 'ls',
            },
          ]}
        />,
      ),
    )
    expect(html).toContain('data-action="command-allow"')
    expect(html).not.toContain('data-action="command-allow-session"')
    expect(html).toContain('助理读过外部内容')
  })

  it('真正的单选提问保持表单，但不出现 "单选" 字样，按钮为 "发送回答"', async () => {
    const html = await renderHtml(
      withClient(<AnswerCard taskId="t1" questions={[{ id: 'q1', text: '选哪个季度？', options: ['Q3', 'Q4'] }]} />),
    )
    expect(html).toContain('Q3')
    expect(html).toContain('发送回答')
    expect(html).not.toContain('单选')
    expect(html).not.toContain('提交回答')
  })

  it('读过外部内容：对话里一行说明，按来源讲清原因', async () => {
    const mk = (payload: Record<string, unknown>) =>
      [ev(1, 'origin_changed', payload)].reduce(
        applyAgentEvent,
        appendUserMessage(initialConversationState(), 't1', '看看这封邮件'),
      )
    expect(await entries(mk({ to: 'autonomous' }))).toContain('因为读取了外部内容')
    expect(await entries(mk({ to: 'autonomous', reason: 'sandbox_output' }))).toContain('命令访问过网络')
    expect(await entries(mk({ to: 'autonomous', reason: 'browser_page' }))).toContain('网页')
  })

  it('对话顶部 "等你处理" 提示条（ADR-425，取代常驻右栏）：有事时一行说明 + "定位"，没有时不出现', async () => {
    const one = await renderHtml(wrap(new QueryClient(), <AttentionBar count={1} onLocate={() => {}} />))
    expect(one).toContain('data-zk="assistant-attention"')
    expect(one).toContain('role="status"')
    expect(one).toContain('有 1 件事等你处理')
    expect(one).toMatch(/data-action="assistant-attention-jump"[^>]*>.*定位/s)
    const many = await renderHtml(wrap(new QueryClient(), <AttentionBar count={3} onLocate={() => {}} />))
    expect(many).toContain('有 3 件事等你处理')
    expect(many).toContain('定位下一件')
    expect(await renderHtml(wrap(new QueryClient(), <AttentionBar count={0} onLocate={() => {}} />))).not.toContain(
      'assistant-attention',
    )
  })

  it('"本对话" 抽屉：本对话已允许直接执行命令，可撤销', async () => {
    const html = await renderHtml(wrap(new QueryClient(), <CommandRuleSection conversationId="c1" />))
    expect(html).toContain('data-zk="assistant-command-rule"')
    expect(html).toContain('本对话已允许助理直接执行命令')
    expect(html).toContain('修改数据仍会请你确认')
    expect(html).toContain('data-action="assistant-command-rule-revoke"')
  })

  it('中断的命令：显示命令与输出，可重新执行 / 跳过', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <PendingEffects
          taskId="t1"
          effects={[
            {
              turnSeq: 2,
              callId: 'c9',
              kind: 'command',
              command: 'python make_report.py',
              output: { exitCode: 137, stdoutTail: 'half' },
            },
          ]}
        />,
      ),
    )
    expect(html).toContain('python make_report.py')
    expect(html).toContain('退出码 137')
    expect(html).toContain('data-action="assistant-effect-rerun"')
    expect(html).toContain('data-action="assistant-effect-skip"')
  })
})
