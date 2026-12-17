import { describe, expect, it } from 'vitest'
import { claudeCodeCommand, mcpAppEndpoints, mcpClientConfig, mcpEndpoints, siteBase } from './mcpConnect.ts'

describe('MCP 接入地址（第 10.10.2 节，ADR-105）', () => {
  it('站点地址取 server.public_url（去掉末尾斜杠），为空时退回当前页面 origin', () => {
    expect(siteBase('https://paas.example.com/', 'http://localhost:4317')).toBe('https://paas.example.com')
    expect(siteBase('', 'http://localhost:4317/')).toBe('http://localhost:4317')
    expect(siteBase(undefined, 'http://localhost:4317')).toBe('http://localhost:4317')
    expect(siteBase('   ', 'https://a.example')).toBe('https://a.example')
  })

  it('聚合、平台、应用正式版与测试版端点', () => {
    const e = mcpEndpoints('https://paas.example.com')
    expect(e.aggregate).toBe('https://paas.example.com/mcp')
    expect(e.platform).toBe('https://paas.example.com/mcp/platform')
    expect(e.app('crm')).toBe('https://paas.example.com/mcp/apps/crm')
    expect(e.appTest('crm')).toBe('https://paas.example.com/mcp/apps/crm/test')
  })

  it('按应用端点：只列出正式版有角色、已上线的应用，名称取品牌标题', () => {
    const rows = mcpAppEndpoints(
      [
        {
          key: 'crm',
          name: 'crm',
          status: 'active',
          myAccess: { prod: true, test: false, admin: false },
          branding: { title: '客户管理', primaryColor: '#3358D4' },
        },
        { key: 'oa', name: '办公', status: 'active', myAccess: { prod: false, test: true, admin: false } },
        { key: 'hr', name: '人事', status: 'building', myAccess: { prod: true, test: true, admin: true } },
      ],
      'https://p.example',
    )
    expect(rows).toEqual([{ key: 'crm', name: '客户管理', url: 'https://p.example/mcp/apps/crm' }])
  })

  it('按应用端点：接入阶段为关闭的应用不列出，其余带上阶段（ADR-105）', () => {
    const acc = { prod: true, test: false, admin: false }
    const rows = mcpAppEndpoints(
      [
        { key: 'crm', name: '客户', status: 'active', myAccess: acc, mcpStage: 'write_confirm' },
        { key: 'oa', name: '办公', status: 'active', myAccess: acc, mcpStage: 'off' },
        { key: 'hr', name: '人事', status: 'active', myAccess: acc },
      ],
      'https://p.example',
    )
    expect(rows.map((r) => [r.key, r.stage])).toEqual([
      ['crm', 'write_confirm'],
      ['hr', undefined],
    ])
  })

  it('客户端配置：标准 mcpServers 写法（type http + url），给令牌时附 Bearer 请求头', () => {
    const plain = JSON.parse(mcpClientConfig('https://p.example/mcp'))
    expect(plain).toEqual({ mcpServers: { zeokeel: { type: 'http', url: 'https://p.example/mcp' } } })
    const withToken = JSON.parse(mcpClientConfig('https://p.example/mcp', '<令牌>'))
    expect(withToken.mcpServers.zeokeel.headers).toEqual({ Authorization: 'Bearer <令牌>' })
  })

  it('Claude Code 命令行添加远程服务器', () => {
    expect(claudeCodeCommand('https://p.example/mcp')).toBe(
      'claude mcp add --transport http zeokeel https://p.example/mcp',
    )
  })
})
