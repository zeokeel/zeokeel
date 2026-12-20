import { describe, expect, it } from 'vitest'
import {
  addArgs,
  draftErrors,
  draftFromServer,
  emptyDraft,
  headersObject,
  type PersonalMcpServer,
  pendingPresets,
  serverStatus,
  testArgs,
  updateArgs,
} from './myMcp.ts'

const server = (o: Partial<PersonalMcpServer> = {}): PersonalMcpServer => ({
  id: 's1',
  title: '工单系统',
  url: 'http://10.0.0.8/mcp',
  transport: 'streamable',
  enabled: true,
  authSet: true,
  headerNames: ['X-Tenant'],
  toolPrefix: 'mcp__jira__',
  toolCount: 2,
  tools: [],
  createdAt: '2026-12-16T09:00:00Z',
  updatedAt: '2026-12-16T09:00:00Z',
  ...o,
})

describe('我的 MCP 连接：表单', () => {
  it('必填与地址格式', () => {
    expect(draftErrors(emptyDraft())).toEqual({ title: 'myMcp.err.title', url: 'myMcp.err.url' })
    expect(draftErrors({ ...emptyDraft(), title: 'a', url: 'ftp://x' }).url).toBe('myMcp.err.urlFormat')
    expect(draftErrors({ ...emptyDraft(), title: 'a', url: 'http://10.0.0.8:8080/mcp' })).toEqual({})
  })

  it('请求头：空行忽略，重复名或非法名报错', () => {
    expect(
      headersObject([
        { name: ' X-A ', value: '1' },
        { name: '', value: '' },
      ]),
    ).toEqual({ 'X-A': '1' })
    expect(
      headersObject([
        { name: 'X-A', value: '1' },
        { name: 'x-a', value: '2' },
      ]),
    ).toBeNull()
    expect(headersObject([{ name: 'bad name', value: '1' }])).toBeNull()
    expect(headersObject([{ name: '', value: 'v' }])).toBeNull()
    const d = {
      ...emptyDraft(),
      title: 'a',
      url: 'http://h/mcp',
      headersTouched: true,
      headers: [{ name: 'a b', value: 'x' }],
    }
    expect(draftErrors(d).headers).toBe('myMcp.err.headers')
  })

  it('新增参数：去空白；令牌与请求头只在填写时带上', () => {
    expect(addArgs({ ...emptyDraft(), title: ' 工单 ', url: ' http://h/mcp ' })).toEqual({
      title: '工单',
      url: 'http://h/mcp',
      transport: 'streamable',
    })
    expect(
      addArgs({
        ...emptyDraft(),
        title: '工单',
        url: 'http://h/mcp',
        transport: 'sse',
        token: ' t ',
        headersTouched: true,
        headers: [{ name: 'X-A', value: '1' }],
      }),
    ).toEqual({ title: '工单', url: 'http://h/mcp', transport: 'sse', token: 't', headers: { 'X-A': '1' } })
  })

  it('编辑：令牌留空不修改；清除令牌；只提交变化的字段', () => {
    const s = server()
    const d = draftFromServer(s)
    expect(d.token).toBe('')
    expect(d.headersTouched).toBe(false)
    expect(updateArgs(d, s)).toEqual({ id: 's1' })
    expect(updateArgs({ ...d, title: '新名字', clearToken: true }, s)).toEqual({
      id: 's1',
      title: '新名字',
      clearToken: true,
    })
    expect(updateArgs({ ...d, token: 'n', url: 'http://h2/mcp' }, s)).toEqual({
      id: 's1',
      url: 'http://h2/mcp',
      token: 'n',
    })
    expect(updateArgs({ ...d, headersTouched: true, headers: [] }, s)).toEqual({ id: 's1', headers: {} })
  })

  it('测试参数：编辑时带 id，未填令牌不发送', () => {
    const s = server()
    expect(testArgs(draftFromServer(s), s)).toEqual({ id: 's1', url: 'http://10.0.0.8/mcp', transport: 'streamable' })
    expect(testArgs({ ...emptyDraft(), url: 'http://h/mcp', token: 'x' })).toEqual({
      url: 'http://h/mcp',
      transport: 'streamable',
      token: 'x',
    })
  })
})

describe('我的 MCP 连接：状态', () => {
  it('管理员关闭 > 已停用 > 出错 > 没有工具 > 正常', () => {
    expect(serverStatus(server(), false)).toBe('adminOff')
    expect(serverStatus(server({ enabled: false }), true)).toBe('off')
    expect(serverStatus(server({ lastError: '连接失败' }), true)).toBe('error')
    expect(serverStatus(server({ toolCount: 0 }), true)).toBe('empty')
    expect(serverStatus(server(), true)).toBe('ok')
  })
})

describe('我的 MCP 连接：内置推荐连接（ADR-497）', () => {
  const presets = [
    { key: 'notion', title: 'Notion', url: 'https://mcp.notion.com/mcp', description: 'n' },
    { key: 'linear', title: 'Linear', url: 'https://mcp.linear.app/mcp', description: 'l' },
  ]
  it('已经连上的（地址相同，忽略大小写与末尾斜杠）不再推荐', () => {
    const list = { allowed: true, max: 20, presets, servers: [server({ url: 'https://MCP.notion.com/mcp/' })] }
    expect(pendingPresets(list).map((p) => p.key)).toEqual(['linear'])
  })
  it('旧服务端没有 presets 时为空', () => {
    expect(pendingPresets({ allowed: true, max: 20, servers: [] })).toEqual([])
  })
})
