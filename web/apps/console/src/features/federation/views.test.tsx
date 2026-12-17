import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ConnectionsTable } from './ConnectionsPage.tsx'
import { DefDiff } from './DefDiff.tsx'
import { ToolsTable } from './FederationPage.tsx'

const def = (description: string) => ({ name: 'search', description, inputSchema: { type: 'object' } })

describe('外部服务视图', () => {
  it('并排 diff：旧 / 新描述各在一侧，外部文本按纯文本显示，变化行被标注', async () => {
    const html = await renderHtml(<DefDiff approved={def('旧描述')} current={def('<img src=x> 新描述')} />)
    expect(html).toContain('旧描述')
    expect(html).toContain('&lt;img src=x&gt; 新描述')
    expect(html).toContain('data-kind="changed"')
    expect(html).toContain('已批准的定义')
  })

  it('未批准时左侧标注尚未批准（英文）', async () => {
    expect(await renderHtml(<DefDiff approved={null} current={def('d')} />, 'en-US')).toContain('(not approved yet)')
  })

  it('工具表：状态（描述已变化）、能力 ID', async () => {
    const html = await renderHtml(
      <ToolsTable
        tools={[
          {
            name: 'search',
            toolKey: 'search',
            capabilityId: 'platform.ext.gh.search',
            status: 'enabled',
            changed: true,
            removed: false,
            kind: 'query',
            risk: 'medium',
            approvedDef: def('a'),
            currentDef: def('b'),
            approvedAt: 't',
          },
        ]}
        selected={[]}
        onSelect={() => {}}
        onReview={() => {}}
      />,
    )
    expect(html).toContain('描述已变化')
    expect(html).toContain('platform.ext.gh.search')
  })

  it('外部服务授权：已授权可断开，未授权 "去授权"，过期 "重新授权"，无需授权的不显示按钮（ADR-236）', async () => {
    const html = await renderHtml(
      <ConnectionsTable
        servers={[
          { id: '1', prefix: 'gh', title: 'GitHub', authType: 'oauth2', connected: true, connectedAt: 't' },
          { id: '2', prefix: 'jira', title: 'Jira', authType: 'oauth2', connected: false },
          { id: '3', prefix: 'wx', title: '天气', authType: 'none', connected: false },
          { id: '4', prefix: 'map', title: '地图', authType: 'apikey', per: 'user', connected: false },
          { id: '5', prefix: 'erp', title: 'ERP', authType: 'apikey', per: 'server', connected: false },
          { id: '6', prefix: 'wiki', title: '知识库', authType: 'oauth2', connected: true, expired: true },
        ]}
        highlight="2"
        onConnect={() => {}}
        onSetKey={() => {}}
        onDisconnect={() => {}}
      />,
    )
    expect(html).toContain('设置 API key')
    expect(html).toContain('已授权')
    expect(html).toContain('未授权')
    expect(html).toContain('已过期')
    expect(html).toContain('重新授权')
    expect(html).toContain('无需授权')
    expect(html).toContain('管理员统一配置')
    expect(html.match(/设置 API key/g)).toHaveLength(1)
    expect(html).toContain('去授权')
    // 不显示技术前缀（折叠在 "给技术人员" 中）
    expect(html).not.toContain('>jira<')
    // 从助理的 "去授权" 链接进入时高亮该服务
    expect(html).toContain('data-highlight="true"')
    // 断开是危险操作：收在行内 "更多" 菜单中（ADR-135）
    expect(html.match(/data-action="row-more"/g)).toHaveLength(2)
  })
})
