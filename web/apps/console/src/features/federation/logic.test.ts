import { describe, expect, it } from 'vitest'
import {
  callbackParams,
  connectionState,
  defDiffRows,
  returnAfterConnect,
  safeReturn,
  serverArgs,
  sideBySide,
  toolState,
} from './logic.ts'

describe('外部服务（第 10.14 节）', () => {
  it('sideBySide：按行对齐旧 / 新文本，标注删除、新增、相同', () => {
    expect(sideBySide('a\nb\nc', 'a\nx\nc')).toEqual([
      { left: 'a', right: 'a', kind: 'same' },
      { left: 'b', right: 'x', kind: 'changed' },
      { left: 'c', right: 'c', kind: 'same' },
    ])
    expect(sideBySide('a', 'a\nb')).toEqual([
      { left: 'a', right: 'a', kind: 'same' },
      { right: 'b', kind: 'added' },
    ])
    expect(sideBySide('a\nb', 'b')).toEqual([
      { left: 'a', kind: 'removed' },
      { left: 'b', right: 'b', kind: 'same' },
    ])
  })

  it('defDiffRows：描述、Schema、注解、HTTP 绑定逐项比较；未批准时旧定义为空', () => {
    const cur = { name: 't', title: 'T', description: '新描述', inputSchema: { type: 'object' } }
    const rows = defDiffRows({ name: 't', title: 'T', description: '旧描述', inputSchema: { type: 'object' } }, cur)
    expect(rows.map((r) => [r.key, r.changed])).toEqual([
      ['title', false],
      ['description', true],
      ['inputSchema', false],
      ['annotations', false],
      ['http', false],
    ])
    expect(defDiffRows(null, cur).find((r) => r.key === 'description')).toEqual({
      key: 'description',
      old: '',
      new: '新描述',
      changed: true,
    })
    expect(rows.find((r) => r.key === 'inputSchema')?.new).toBe('{\n  "type": "object"\n}')
  })

  it('toolState：unsupported > removed > changed > status', () => {
    expect(toolState({ status: 'enabled', changed: true, removed: false })).toBe('changed')
    expect(toolState({ status: 'pending', changed: false, removed: true })).toBe('removed')
    expect(toolState({ status: 'pending', changed: false, removed: false, unsupportedReason: 'x' })).toBe('unsupported')
    expect(toolState({ status: 'disabled', changed: false, removed: false })).toBe('disabled')
  })

  it('callbackParams：state 与 code；外部返回 error 时给出错误', () => {
    expect(callbackParams('?state=s1&code=c1')).toEqual({ ok: true, state: 's1', code: 'c1' })
    expect(callbackParams('?error=access_denied&state=s1')).toEqual({ ok: false, error: 'access_denied' })
    expect(callbackParams('?state=s1')).toEqual({ ok: false, error: 'invalid_request' })
  })

  it('safeReturn：只允许站内相对路径', () => {
    expect(safeReturn('/me/connections?x=1')).toBe('/me/connections?x=1')
    expect(safeReturn('//evil.com')).toBe('/me/connections')
    expect(safeReturn('https://evil.com')).toBe('/me/connections')
    expect(safeReturn(null)).toBe('/me/connections')
  })

  it('connectionState：无需授权 / 管理员统一配置 / 已授权 / 已过期 / 未授权', () => {
    const base = { id: '1', prefix: 'p', title: 'T', connected: false }
    expect(connectionState({ ...base, authType: 'none' })).toBe('none')
    expect(connectionState({ ...base, authType: 'apikey', per: 'server' })).toBe('shared')
    expect(connectionState({ ...base, authType: 'oauth2', connected: true })).toBe('connected')
    expect(connectionState({ ...base, authType: 'oauth2', connected: true, expired: true })).toBe('expired')
    expect(connectionState({ ...base, authType: 'oauth2' })).toBe('disconnected')
    expect(connectionState({ ...base, authType: 'apikey', per: 'user' })).toBe('disconnected')
  })

  it('returnAfterConnect：授权完成回到来源页并带上 connected=<服务>，只允许站内地址', () => {
    expect(returnAfterConnect('/me/connections', 's1')).toBe('/me/connections?connected=s1')
    expect(returnAfterConnect('/me/connections?connect=s1', 's1')).toBe('/me/connections?connected=s1')
    expect(returnAfterConnect('//evil.com', 's1')).toBe('/me/connections?connected=s1')
    expect(returnAfterConnect('/me/connections', null)).toBe('/me/connections')
  })

  it('serverArgs：按认证类型组装 auth；只写字段留空表示不修改', () => {
    const base = { prefix: 'gh', kind: 'mcp' as const, title: ' GitHub ', url: 'https://x/mcp' }
    expect(serverArgs({ ...base, authType: 'none' })).toEqual({
      title: 'GitHub',
      url: 'https://x/mcp',
      auth: { type: 'none' },
    })
    expect(
      serverArgs({
        ...base,
        authType: 'oauth2',
        authorizationEndpoint: 'https://a',
        tokenEndpoint: 'https://t',
        clientId: 'c',
        scopes: 'repo  read',
        clientSecret: 's',
      }),
    ).toEqual({
      title: 'GitHub',
      url: 'https://x/mcp',
      auth: {
        type: 'oauth2',
        authorizationEndpoint: 'https://a',
        tokenEndpoint: 'https://t',
        clientId: 'c',
        scopes: ['repo', 'read'],
      },
      clientSecret: 's',
    })
    expect(
      serverArgs({
        ...base,
        authType: 'apikey',
        keyIn: 'header',
        keyName: 'Authorization',
        scheme: 'Bearer',
        per: 'server',
        apiKey: 'k',
      }),
    ).toEqual({
      title: 'GitHub',
      url: 'https://x/mcp',
      auth: { type: 'apikey', in: 'header', name: 'Authorization', scheme: 'Bearer', per: 'server' },
      apiKey: 'k',
    })
    expect(
      serverArgs({ ...base, authType: 'apikey', keyIn: 'query', keyName: 'key', per: 'user', apiKey: 'ignored' }),
    ).toEqual({
      title: 'GitHub',
      url: 'https://x/mcp',
      auth: { type: 'apikey', in: 'query', name: 'key', per: 'user' },
    })
  })
})
