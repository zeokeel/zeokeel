import { describe, expect, it } from 'vitest'
import { apiTokenCurl, apiTokenExample, buildTokenScopes, parseTokenScope, scopeSelection } from './apiTokens.ts'

describe('访问令牌 scope（ADR-080）', () => {
  it('按平台与应用的访问级别生成 scope，不访问的省略', () => {
    expect(buildTokenScopes({ platform: 'read', apps: { crm: 'write', hr: 'none', oa: 'admin' } })).toEqual([
      'platform:read',
      'app:crm:write',
      'app:oa:admin',
    ])
    expect(buildTokenScopes({ platform: 'none', apps: {} })).toEqual([])
  })

  it('解析 scope 为平台或应用与级别', () => {
    expect(parseTokenScope('platform:write')).toEqual({ target: 'platform', level: 'write' })
    expect(parseTokenScope('app:crm:read')).toEqual({ target: 'app', app: 'crm', level: 'read' })
    expect(parseTokenScope('offline_access')).toBeUndefined()
  })

  it('scope 列表还原为选择', () => {
    expect(scopeSelection(['platform:read', 'app:crm:admin'])).toEqual({ platform: 'read', apps: { crm: 'admin' } })
  })

  it('curl 示例：站点地址 + Bearer + JSON', () => {
    const s = apiTokenCurl('https://paas.example.com/', 'zkp_X', 'crm.customer.query')
    expect(s).toContain('curl -s https://paas.example.com/api/call/crm.customer.query')
    expect(s).toContain("-H 'Authorization: Bearer zkp_X'")
    expect(s).toContain("-H 'Content-Type: application/json'")
    expect(s).toContain("-d '{}'")
  })

  it('示例：有平台访问时调用 "我的信息"，只有应用访问时列出该应用可用的能力', () => {
    expect(apiTokenExample('https://h', 't', ['app:crm:read', 'platform:read'])).toContain('/api/call/platform.user.me')
    const s = apiTokenExample('https://h', 't', ['app:crm:read'])
    expect(s).toContain("curl -s 'https://h/api/capabilities?app=crm'")
    expect(s).toContain("-H 'Authorization: Bearer t'")
  })
})
