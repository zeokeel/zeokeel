import { describe, expect, it } from 'vitest'
import { AppSettingsView } from '../features/app-admin/AppSettingsPage.tsx'
import { McpAdminCard, McpConnectView } from './McpConnect.tsx'
import { renderHtml } from './testing.tsx'

const apps = [{ key: 'crm', name: '客户管理', url: 'https://p.example/mcp/apps/crm' }]

describe('MCP 接入入口（ADR-105）', () => {
  it('个人设置：聚合地址、可复制、说明一个地址覆盖全部应用', async () => {
    const html = await renderHtml(<McpConnectView base="https://p.example" apps={apps} />)
    expect(html).toContain('https://p.example/mcp<')
    expect(html).toContain('data-zk="mcp-aggregate"')
    expect(html).toContain('data-action="copy"')
    expect(html).toContain('一个地址即可访问你有权限的全部应用')
  })

  it('个人设置：可选的平台端点与按应用端点', async () => {
    const html = await renderHtml(<McpConnectView base="https://p.example" apps={apps} />)
    expect(html).toContain('https://p.example/mcp/platform')
    expect(html).toContain('https://p.example/mcp/apps/crm')
    expect(html).toContain('客户管理')
  })

  it('个人设置：标准配置片段、命令行写法、OAuth 与令牌两种登录方式，链接到 API 令牌页', async () => {
    const html = await renderHtml(<McpConnectView base="https://p.example" apps={apps} />)
    expect(html).toContain('mcpServers')
    expect(html).toContain('&quot;type&quot;: &quot;http&quot;')
    expect(html).toContain('claude mcp add --transport http zeokeel https://p.example/mcp')
    expect(html).toContain('Bearer')
    expect(html).toContain('href="/me/api-tokens"')
    expect(html).toContain('浏览器')
  })

  it('个人设置：应用行旁以小标签显示接入阶段（ADR-105）', async () => {
    const html = await renderHtml(
      <McpConnectView
        base="https://p.example"
        apps={[
          { key: 'crm', name: '客户管理', url: 'https://p.example/mcp/apps/crm', stage: 'readonly' },
          { key: 'oa', name: '办公', url: 'https://p.example/mcp/apps/oa', stage: 'write_confirm' },
          { key: 'hr', name: '人事', url: 'https://p.example/mcp/apps/hr', stage: 'write' },
        ]}
      />,
    )
    expect(html).toContain('data-zk="mcp-stage"')
    expect(html).toContain('>只读<')
    expect(html).toContain('>写入需确认<')
    expect(html).toContain('>可写入<')
  })

  it('个人设置（ADR-236）：配置片段与单独端点折叠在 "给技术人员" 中，内容仍可检索', async () => {
    const html = await renderHtml(<McpConnectView base="https://p.example" apps={apps} techLabel="给技术人员" />)
    expect(html).toContain('data-zk="for-tech"')
    expect(html).toContain('给技术人员')
    expect(html).toContain('mcpServers')
    expect(html).toContain('https://p.example/mcp/apps/crm')
    expect(html.indexOf('data-zk="mcp-aggregate"')).toBeLessThan(html.indexOf('data-zk="for-tech"'))
  })

  it('个人设置：英文界面', async () => {
    const html = await renderHtml(<McpConnectView base="https://p.example" apps={[]} />, 'en-US')
    expect(html).toContain('One address gives access to every app you can use')
  })

  it('平台管理：聚合地址与客户端策略说明', async () => {
    const html = await renderHtml(<McpAdminCard base="https://p.example" />)
    expect(html).toContain('https://p.example/mcp<')
    expect(html).toContain('https://p.example/mcp/platform')
    expect(html).toContain('访问策略')
    expect(html).toContain('较低')
  })

  it('应用设置：本应用端点、有测试版时附测试端点、阶段的业务说明', async () => {
    const html = await renderHtml(
      <AppSettingsView
        app="crm"
        base="https://p.example"
        hasTest
        mcp={{ stage: 'write_confirm' }}
        policies={undefined}
        canManagePolicies={false}
      />,
    )
    expect(html).toContain('https://p.example/mcp/apps/crm<')
    expect(html).toContain('https://p.example/mcp/apps/crm/test')
    expect(html).toContain('每次修改都要有人在平台上确认')
    expect(html).not.toContain('不会出现在聚合地址中')
  })

  it('应用设置：阶段为关闭时提示不会出现在聚合地址中；没有测试版时不显示测试端点', async () => {
    const html = await renderHtml(
      <AppSettingsView
        app="crm"
        base="https://p.example"
        mcp={{ stage: 'off' }}
        policies={undefined}
        canManagePolicies={false}
      />,
    )
    expect(html).toContain('不会出现在聚合地址中')
    expect(html).not.toContain('/mcp/apps/crm/test')
  })
})
