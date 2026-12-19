import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { ME_KEY, PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { APPS_QUERY_KEY } from '../shared/apps.ts'
import { renderHtml } from '../shared/testing.tsx'
import { BackToAi, ShellFrame } from './ShellFrame.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function render(node: ReactNode, opts: { caps?: string[]; abilities?: string[]; path?: string } = {}) {
  const qc = new QueryClient()
  qc.setQueryData(ME_KEY, { id: 'u1', username: 'sales1', displayName: '张销售' })
  qc.setQueryData(APPS_QUERY_KEY, [])
  qc.setQueryData(['capabilities', ''], new Set(opts.caps ?? ['platform.assistant.personal.chat']))
  qc.setQueryData(PERMISSIONS_QUERY_KEY, { abilities: opts.abilities ?? [], apps: [] })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    opts.path ?? '/apps',
  )
}

const aside = (html: string) => /<aside[^>]*data-zk="app-sider"[^>]*>(.*?)<\/aside>/s.exec(html)?.[1] ?? ''

describe('统一外壳（ADR-424：没有顶部 header）', () => {
  it('没有顶栏：品牌 → 搜索 → 侧栏内容 → 底部（头像与个人菜单、任务、通知）', async () => {
    const html = await render(
      <ShellFrame label="导航" nav={() => <p data-zk="nav-body">导航</p>}>
        <p>内容</p>
      </ShellFrame>,
    )
    expect(html).not.toMatch(/<header\b/)
    expect(html).not.toContain('data-zk="console-topbar"')
    expect(html).not.toContain('data-zk="topbar-actions"')
    const side = aside(html)
    const order = ['sidebar-brand', 'role="searchbox"', 'data-zk="nav-body"', 'data-zk="sidebar-dock"'].map((k) =>
      side.indexOf(k),
    )
    expect(order.every((i) => i >= 0)).toBe(true)
    expect(order).toEqual([...order].sort((a, b) => a - b))
    const dock = /data-zk="sidebar-dock"(.*)$/s.exec(side)?.[1] ?? ''
    expect(dock).toContain('data-action="user-menu"')
    expect(dock).toContain('张销售')
    expect(dock).toContain('data-action="task-center"')
    expect(dock).toContain('data-action="notification-bell"')
    // 没有管理项：没有 "管理后台" 入口
    expect(dock).not.toContain('data-action="admin-entry"')
    // 唯一的 main 地标，"跳到主要内容" 的目标
    expect(html.match(/<main\b/g)).toHaveLength(1)
    expect(html).toMatch(/<main[^>]*id="main"/)
  })

  it('不能用个人助理时没有任务中心', async () => {
    const html = await render(<ShellFrame label="导航" nav={() => null} />, { caps: [] })
    expect(aside(html)).not.toContain('data-action="task-center"')
    expect(aside(html)).toContain('data-action="notification-bell"')
  })

  it('有管理项时底部头像旁有 "管理后台" 入口', async () => {
    const html = await render(<ShellFrame label="导航" nav={() => null} adminHref="/admin/users" />)
    expect(aside(html)).toMatch(
      /data-action="admin-entry"[^>]*href="\/admin\/users"|href="\/admin\/users"[^>]*data-action="admin-entry"/,
    )
    expect(aside(html)).toContain('aria-label="管理后台"')
    // 入口带文字 "管理"，不只是一个图标（ADR-487）
    expect(aside(html)).toMatch(/data-action="admin-entry"[\s\S]*?<span class="zk-shell-dock-label">管理<\/span>/)
  })

  it('页面工具条：有内容时才显示，在内容区顶部（不是 header）', async () => {
    const none = await render(<ShellFrame label="导航" nav={() => null} />)
    expect(none).not.toContain('data-zk="shell-pagebar"')
    const bar = await render(<ShellFrame label="导航" nav={() => null} bar={<span data-zk="bar-body" />} />)
    expect(bar).toMatch(/data-zk="shell-pagebar"[^>]*>.*data-zk="bar-body"/s)
    expect(bar).not.toMatch(/<header\b/)
  })

  it('"返回 AI" 回到 AI 首页', async () => {
    const html = await render(<BackToAi />)
    expect(html).toMatch(/href="\/assistant"[^>]*>.*返回 AI/s)
    expect(html).toContain('data-action="back-to-ai"')
  })
})
