import { describe, expect, it } from 'vitest'
import type { ConnectorCard } from '../../shared/connectors.ts'
import { sessionMenu } from '../../shared/connectors.ts'
import { renderHtml } from '../../shared/testing.tsx'
import { ConnectorChip, SessionMenuContent } from './McpSessionMenu.tsx'

// 本次对话使用的连接器（第 23.5.7.1 节，ADR-444）：
// 入口在输入框工具行、附件按钮旁边：小图标（最多 3 个、不叠放，多出 +N）+ 待授权提示；菜单里看图标 + 名称 + 开关。

const ID = '0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a'
const render = (servers: Parameters<typeof sessionMenu>[1]) =>
  renderHtml(
    <SessionMenuContent menu={sessionMenu([], servers)} busy={false} onConnector={() => {}} onCustom={() => {}} />,
  )

describe('会话连接器菜单：失败的自定义连接', () => {
  it('安装失败：显示 "安装失败" 与 "去查看"（跳到连接器页对应卡片），没有已开启的开关', async () => {
    const h = await render({
      allowed: true,
      servers: [{ id: ID, title: '每日小贴士', enabled: true, stdio: { installState: 'failed', needsInstall: true } }],
    })
    expect(h).toContain('每日小贴士')
    expect(h).toContain('data-failed="install"')
    expect(h).toContain('安装失败')
    expect(h).toContain(`href="/me/connectors?mcp=${ID}#custom"`)
    expect(h).toContain('去查看')
    expect(h).not.toContain('data-action="mcp-session-toggle"')
    expect(h).not.toContain('ant-switch-checked')
  })
  it('启动失败：显示 "启动失败"', async () => {
    const h = await render({
      allowed: true,
      servers: [
        {
          id: ID,
          title: '本地脚本',
          enabled: true,
          lastError: '没能启动',
          stdio: { installState: 'ready', needsInstall: false },
        },
      ],
    })
    expect(h).toContain('data-failed="start"')
    expect(h).toContain('启动失败')
    expect(h).not.toContain('ant-switch-checked')
  })
  it('正常的连接仍是开关', async () => {
    const h = await render({
      allowed: true,
      servers: [{ id: ID, title: '工单', enabled: true, stdio: { installState: 'ready', needsInstall: true } }],
    })
    expect(h).toContain('data-action="mcp-session-toggle"')
    expect(h).toContain('ant-switch-checked')
    expect(h).not.toContain('去查看')
  })
})

const card = (name: string, title: string, over: Partial<ConnectorCard> = {}): ConnectorCard => ({
  name,
  title,
  vendor: '',
  description: '',
  version: '1',
  iconData: '',
  abilities: [],
  status: 'available',
  statusText: '',
  hint: '',
  action: 'detail',
  mode: 'org',
  modeText: '',
  authOptions: [],
  enabled: true,
  ...over,
})

describe('输入框工具行的连接器入口（ADR-444，WorkBuddy 方式）', () => {
  it('在用的系统小图标最多 3 个、6px 间距不叠放，多出的显示 +N；无障碍名称列出在用的连接器', async () => {
    const m = sessionMenu([card('a', '飞书'), card('b', '钉钉'), card('c', '企业微信'), card('d', '演示')], {
      allowed: true,
      servers: [{ id: ID, title: '工单', enabled: true }],
    })
    const h = await renderHtml(<ConnectorChip menu={m} />)
    expect(h).toContain('data-action="mcp-session-open"')
    expect(h).toContain('data-state="active"')
    expect((h.match(/data-zk="connector-chip-icon"/g) ?? []).length).toBe(3)
    expect(h).toMatch(/data-zk="connector-chip-icons"[^>]*gap:6px/)
    expect(h).not.toContain('data-first')
    expect(h).toContain('+2')
    expect(h).toContain('aria-label="本次对话使用的连接器：飞书、钉钉、企业微信、演示、工单"')
  })
  it('待授权用警示色（多个带数量，无障碍名称也带上）；都关掉时为连接器图标 + 小红点；只有待授权时也给入口', async () => {
    const mixed = await renderHtml(
      <ConnectorChip
        menu={sessionMenu(
          [
            card('a', '飞书'),
            card('b', '钉钉', { status: 'not_connected' }),
            card('c', '企业微信', { status: 'expired' }),
          ],
          undefined,
        )}
      />,
    )
    expect((mixed.match(/data-zk="connector-chip-icon"/g) ?? []).length).toBe(1)
    expect(mixed).toMatch(/data-zk="connector-chip-authorize"[^>]*>待授权 2</)
    expect(mixed).toContain('aria-label="本次对话使用的连接器：飞书 · 待授权 2"')
    const off = await renderHtml(
      <ConnectorChip menu={sessionMenu([card('a', '飞书', { sessionEnabled: false })], undefined)} />,
    )
    expect(off).toContain('data-state="off"')
    expect(off).not.toContain('data-zk="connector-chip-icon"')
    expect(off).toContain('ant-badge-dot')
    const authOnly = await renderHtml(
      <ConnectorChip menu={sessionMenu([card('a', '飞书', { status: 'not_connected' })], undefined)} />,
    )
    expect(authOnly).toContain('data-state="auth"')
    expect(authOnly).toContain('data-zk="connector-chip-authorize"')
    expect(authOnly).toContain('待授权')
    expect(authOnly).not.toContain('data-zk="connector-chip-icon"')
  })
  it('菜单行：图标 + 名称 + 开关（系统身份在菜单里，标签左、开关右）；自定义连接没有包内图标时用首字', async () => {
    const m = sessionMenu([card('a', '飞书', { iconData: 'data:image/svg+xml;base64,PHN2Zy8+' })], {
      allowed: true,
      servers: [{ id: ID, title: '工单', enabled: true }],
    })
    const h = await renderHtml(<SessionMenuContent menu={m} busy={false} onConnector={() => {}} onCustom={() => {}} />)
    const connectorRow = h.slice(h.indexOf('data-kind="connector"'), h.indexOf('data-kind="custom"'))
    expect(connectorRow).toContain('<img')
    expect(connectorRow).toContain('src="data:image/svg+xml;base64,PHN2Zy8+"')
    expect(connectorRow).toContain('飞书')
    expect(connectorRow).toContain('data-action="connector-session-toggle"')
    expect(connectorRow.indexOf('飞书')).toBeLessThan(connectorRow.indexOf('connector-session-toggle'))
    const customRow = h.slice(h.indexOf('data-kind="custom"'))
    expect(customRow).toContain('工')
    expect(customRow).not.toContain('<img')
    expect(customRow).toContain('data-action="mcp-session-toggle"')
  })
  it('菜单：待授权的连接器给 "去授权"；还没开始对话时开关不可用并说明', async () => {
    const m = sessionMenu(
      [card('a', '飞书'), card('b', '钉钉', { status: 'not_connected', action: 'authorize' })],
      undefined,
    )
    const h = await renderHtml(
      <SessionMenuContent menu={m} busy={false} noConversation onConnector={() => {}} onCustom={() => {}} />,
    )
    expect(h).toContain('开始对话后，可以只对这次对话关闭某个连接器')
    expect(h).toContain('需要你授权')
    expect(h).toContain('data-action="connector-session-authorize"')
    expect(h).toContain('去授权')
    expect(h).toContain('ant-switch-disabled')
    expect(h).toContain('管理连接器')
  })
})
