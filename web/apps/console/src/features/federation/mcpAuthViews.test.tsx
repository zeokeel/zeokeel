import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { McpAuthPanel } from './McpAuthPanel.tsx'
import { McpConnectionCard } from './McpConnectionCard.tsx'
import type { AuthState } from './mcpAuth.ts'
import type { PersonalMcpServer } from './myMcp.ts'

const client = { call: async () => ({}) } as unknown as ApiClient
const wrap = (n: ReactNode) => (
  <RendererProvider client={client}>
    <App>{n}</App>
  </RendererProvider>
)
const wrapQ = (n: ReactNode) => <QueryClientProvider client={new QueryClient()}>{wrap(n)}</QueryClientProvider>
const conn = (o: Partial<PersonalMcpServer> = {}): PersonalMcpServer => ({
  id: 's1',
  title: '工单系统',
  url: 'https://mcp.example.com/mcp',
  transport: 'streamable',
  enabled: true,
  authSet: false,
  headerNames: [],
  toolPrefix: 'mcp__gd__',
  toolCount: 2,
  tools: [{ name: 'get_issue', title: '读取工单', readOnly: true }],
  createdAt: 't',
  updatedAt: 't',
  authKind: 'oauth',
  needsReauth: false,
  ...o,
})
const noop = () => {}
const card = (s: PersonalMcpServer, highlight = false) =>
  wrap(
    <McpConnectionCard
      s={s}
      allowed
      busy={false}
      highlight={highlight}
      onToggle={noop}
      onEdit={noop}
      onRefresh={noop}
      onDelete={noop}
      onReauthorized={noop}
    />,
  )
// 员工界面不出现技术词（第 23.5.7.6 节）
const TECH = ['OAuth', 'oauth', 'token', 'Token', 'scope', 'PKCE']
const noTech = (html: string) => {
  const text = html.replace(/<[^>]+>/g, ' ')
  for (const w of TECH) expect(text).not.toContain(w)
}

describe('自定义连接卡片（ADR-380）', () => {
  it('登录授权正常：显示 "已登录授权"，没有重新授权提示', async () => {
    const html = await renderHtml(card(conn()))
    expect(html).toContain('已登录授权')
    expect(html).toContain('data-status="ok"')
    expect(html).not.toContain('data-action="my-mcp-reauthorize"')
    noTech(html)
  })
  it('授权过期：橙色 "需要重新授权" 与按钮；从助理链接进入时说明原因', async () => {
    const html = await renderHtml(card(conn({ needsReauth: true, lastError: '授权已过期，需要重新授权' })))
    expect(html).toContain('data-status="reauth"')
    expect(html).toContain('需要重新授权')
    expect(html).toContain('data-action="my-mcp-reauthorize"')
    expect(html).not.toContain('data-zk="my-mcp-error"')
    noTech(html)
    expect(await renderHtml(card(conn({ needsReauth: true }), true))).toContain('助理需要你重新授权这个连接')
  })
})

describe('登录授权进度（ADR-379）', () => {
  const base: AuthState = { phase: 'waiting', flowId: 'f', authorizeUrl: 'https://as.example.com/authorize?x=1' }
  const panel = (s: AuthState) =>
    renderHtml(<McpAuthPanel state={s} onReopen={noop} onRestart={noop} onCancel={noop} />)
  it('等待：提示在新窗口完成，给出 "没看到窗口" 链接', async () => {
    const html = await panel(base)
    expect(html).toContain('正在等待你在新窗口里完成授权')
    expect(html).toContain('没看到窗口？点这里打开授权页')
    expect(html).toContain('href="https://as.example.com/authorize?x=1"')
  })
  it('被拦截：说明并给出打开授权页的链接', async () => {
    const html = await panel({ ...base, phase: 'blocked' })
    expect(html).toContain('浏览器拦截了授权窗口')
    expect(html).toContain('点这里打开授权页')
  })
  it('窗口关了还没完成：停在 "正在等待授权结果"，可重新打开', async () => {
    const html = await panel({ ...base, phase: 'notDone' })
    expect(html).toContain('正在等待授权结果')
    expect(html).toContain('data-action="my-mcp-auth-reopen"')
  })
  it('失败与超时：原因与 "重新开始"', async () => {
    const f = await panel({ ...base, phase: 'failed', error: '你在对方页面没有同意授权，连接没有建立' })
    expect(f).toContain('你在对方页面没有同意授权')
    expect(f).toContain('data-action="my-mcp-auth-restart"')
    expect(await panel({ ...base, phase: 'expired' })).toContain('授权等待超时')
  })
  it('完成：已授权，读取到 N 个工具与工具清单', async () => {
    const html = await panel({ ...base, phase: 'done', connection: conn() })
    expect(html).toContain('已授权，读取到 2 个工具')
    expect(html).toContain('读取工单')
    noTech(html)
  })
})

// 命令型连接失败时的主操作（r7 复查 N1）：只是没能启动 → "重新启动"；没装好 → "重新安装"
describe('命令型连接失败的主操作', () => {
  const stdioConn = (needsInstall: boolean) =>
    conn({
      transport: 'stdio',
      url: '',
      authKind: 'static',
      toolCount: 0,
      tools: [],
      lastError: '「每日小贴士」没能启动：电脑环境启动这个命令时出错了',
      stdio: {
        kind: needsInstall ? 'npm' : 'command',
        commandLine: needsInstall ? 'npx -y @acme/x' : 'python3 tips.py',
        package: needsInstall ? '@acme/x' : '',
        envNames: [],
        installState: 'failed',
        installedAt: null,
        lastStartedAt: null,
        running: false,
        lastExit: null,
        lastExitAt: null,
        installDir: '/mnt/workspace/.zeokeel/mcp/x',
        offline: [],
        timeoutSec: 60,
        needsInstall,
      },
    } as Partial<PersonalMcpServer>)
  const stdioCard = (s: PersonalMcpServer) =>
    wrapQ(
      <McpConnectionCard
        s={s}
        allowed
        busy={false}
        onToggle={noop}
        onEdit={noop}
        onRefresh={noop}
        onDelete={noop}
        onReauthorized={noop}
        onReinstall={noop}
        onRestart={noop}
      />,
    )
  const errorBox = (html: string) => html.slice(html.indexOf('data-zk="my-mcp-error"'))
  it('启动失败：错误提示里主按钮是"重新启动"', async () => {
    const box = errorBox(await renderHtml(stdioCard(stdioConn(false))))
    expect(box).toContain('data-action="my-mcp-restart"')
    expect(box).toContain('重新启动')
    expect(box).not.toContain('data-action="my-mcp-error-reinstall"')
  })
  it('安装失败：错误提示里主按钮仍是"重新安装"', async () => {
    const box = errorBox(await renderHtml(stdioCard(stdioConn(true))))
    expect(box).toContain('data-action="my-mcp-error-reinstall"')
    expect(box).not.toContain('data-action="my-mcp-restart"')
  })
})
