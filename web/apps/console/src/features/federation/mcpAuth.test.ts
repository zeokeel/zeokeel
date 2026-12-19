import { describe, expect, it } from 'vitest'
import {
  AUTH_MESSAGE_TYPE,
  authMessage,
  authReducer,
  callbackParams,
  cardHighlighted,
  connectArgs,
  emptyConnectDraft,
  initialAuth,
  isAuthMessage,
  listenAuthMessages,
  notifyAuthDone,
  reauthTarget,
  viewTarget,
  wizardPhase,
} from './mcpAuth.ts'
import { type PersonalMcpServer, serverStatus } from './myMcp.ts'

const conn = (o: Partial<PersonalMcpServer> = {}): PersonalMcpServer => ({
  id: 's1',
  title: '工单系统',
  url: 'https://mcp.example.com/mcp',
  transport: 'streamable',
  enabled: true,
  authSet: false,
  headerNames: [],
  toolPrefix: 'mcp__gd__',
  toolCount: 3,
  tools: [],
  createdAt: '2026-12-16T09:00:00Z',
  updatedAt: '2026-12-16T09:00:00Z',
  authKind: 'oauth',
  needsReauth: false,
  ...o,
})

describe('添加连接向导：参数（第 23.5.7.3 节 D，ADR-379）', () => {
  it('只填名称和地址时只发这两项与传输方式', () => {
    const d = { ...emptyConnectDraft(), title: ' 工单 ', url: ' https://mcp.example.com/mcp ' }
    expect(connectArgs(d)).toEqual({ title: '工单', url: 'https://mcp.example.com/mcp', transport: 'streamable' })
  })
  it('高级选项：Client ID、应用密钥、请求头与令牌都带上；空的不带', () => {
    const d = {
      ...emptyConnectDraft(),
      title: '工单',
      url: 'https://m/mcp',
      transport: 'sse' as const,
      clientId: ' cid ',
      clientSecret: 'sec',
      token: ' t ',
      headers: [
        { name: 'X-Tenant', value: 'acme' },
        { name: '', value: '' },
      ],
    }
    expect(connectArgs(d)).toEqual({
      title: '工单',
      url: 'https://m/mcp',
      transport: 'sse',
      clientId: 'cid',
      clientSecret: 'sec',
      token: 't',
      headers: { 'X-Tenant': 'acme' },
    })
  })
})

describe('向导阶段：按探测结果分流', () => {
  it('ready / authorize / need_token / need_client_id / unreachable', () => {
    expect(wizardPhase({ result: 'ready', callbackUrl: 'x', toolCount: 2, tools: [] })).toBe('ready')
    expect(wizardPhase({ result: 'authorize', callbackUrl: 'x', flowId: 'f', authorizeUrl: 'https://a' })).toBe(
      'authorize',
    )
    expect(wizardPhase({ result: 'need_token', callbackUrl: 'x' })).toBe('needToken')
    expect(wizardPhase({ result: 'need_client_id', callbackUrl: 'x' })).toBe('needClientId')
    expect(wizardPhase({ result: 'unreachable', callbackUrl: 'x', error: '连不上' })).toBe('unreachable')
  })
})

describe('授权窗口状态机', () => {
  const flow = { flowId: 'f1', authorizeUrl: 'https://as/authorize?x=1' }
  it('窗口打开 → 等待；被拦截 → blocked（显示链接），之后仍轮询', () => {
    expect(authReducer(initialAuth, { type: 'opened', flow, popup: true })).toMatchObject({
      phase: 'waiting',
      flowId: 'f1',
    })
    const b = authReducer(initialAuth, { type: 'opened', flow, popup: false })
    expect(b).toMatchObject({ phase: 'blocked', authorizeUrl: flow.authorizeUrl })
  })
  it('窗口关闭但仍在等待 → 还没有完成授权；重新打开回到等待', () => {
    let s = authReducer(initialAuth, { type: 'opened', flow, popup: true })
    s = authReducer(s, { type: 'closed' })
    expect(s.phase).toBe('notDone')
    s = authReducer(s, { type: 'opened', flow, popup: true })
    expect(s.phase).toBe('waiting')
  })
  it('状态 done / failed / expired', () => {
    const w = authReducer(initialAuth, { type: 'opened', flow, popup: true })
    expect(authReducer(w, { type: 'status', status: { status: 'done', connection: conn() } })).toMatchObject({
      phase: 'done',
      connection: { id: 's1' },
    })
    expect(authReducer(w, { type: 'status', status: { status: 'failed', error: '你没有同意' } })).toMatchObject({
      phase: 'failed',
      error: '你没有同意',
    })
    expect(authReducer(w, { type: 'status', status: { status: 'expired' } }).phase).toBe('expired')
    // 仍在等待：阶段不变
    expect(authReducer(w, { type: 'status', status: { status: 'waiting' } }).phase).toBe('waiting')
  })
  it('完成后的迟到事件不改变结果；取消回到初始', () => {
    let s = authReducer(initialAuth, { type: 'opened', flow, popup: true })
    s = authReducer(s, { type: 'status', status: { status: 'done', connection: conn() } })
    expect(authReducer(s, { type: 'closed' }).phase).toBe('done')
    expect(authReducer(s, { type: 'status', status: { status: 'waiting' } }).phase).toBe('done')
    expect(authReducer(s, { type: 'reset' })).toEqual(initialAuth)
  })
})

describe('回调页与原页面的消息', () => {
  // 授权弹窗跳到对方站点后，window.opener / win.closed 不可靠（COOP，ADR-484）：回调页另经 BroadcastChannel 通知同源的原页面
  it('没有 opener 时经 BroadcastChannel 通知原页面', async () => {
    const got: string[] = []
    const stop = listenAuthMessages((m) => got.push(m.status))
    notifyAuthDone('done', null)
    await new Promise((ok) => setTimeout(ok, 50))
    stop()
    expect(got).toEqual(['done'])
  })
  it('只接受本站同源、类型正确的消息', () => {
    const m = authMessage('done')
    expect(m).toEqual({ type: AUTH_MESSAGE_TYPE, status: 'done' })
    expect(isAuthMessage(m)).toBe(true)
    expect(isAuthMessage({ type: 'other' })).toBe(false)
    expect(isAuthMessage('done')).toBe(false)
    expect(isAuthMessage(null)).toBe(false)
  })
  it('回调参数：code + state；对方返回 error 时带上 error', () => {
    expect(callbackParams('?code=c1&state=s1')).toEqual({ state: 's1', code: 'c1' })
    expect(callbackParams('?error=access_denied&state=s1')).toEqual({ state: 's1', error: 'access_denied' })
    expect(callbackParams('?code=c1')).toBeNull()
  })
  it('重新授权直达：?reauthorize=<id>', () => {
    expect(reauthTarget('?reauthorize=0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a')).toBe(
      '0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a',
    )
    expect(reauthTarget('?reauthorize=<script>')).toBeUndefined()
    expect(reauthTarget('')).toBeUndefined()
  })
  it('从会话菜单 "去查看" 直达：?mcp=<id>（r7 遗留 3）', () => {
    expect(viewTarget('?mcp=0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a')).toBe('0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a')
    expect(viewTarget('?mcp=<script>')).toBeUndefined()
    expect(viewTarget('')).toBeUndefined()
  })
  it('卡片高亮：?mcp=<id> 直接高亮；?reauthorize=<id> 只在需要重新授权时高亮', () => {
    const id = '0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a'
    expect(cardHighlighted(conn({ id }), `?mcp=${id}`)).toBe(true)
    expect(cardHighlighted(conn({ id: 'other' }), `?mcp=${id}`)).toBe(false)
    expect(cardHighlighted(conn({ id, needsReauth: true }), `?reauthorize=${id}`)).toBe(true)
    expect(cardHighlighted(conn({ id, needsReauth: false }), `?reauthorize=${id}`)).toBe(false)
    expect(cardHighlighted(conn({ id }), '')).toBe(false)
  })
})

describe('连接卡片状态：需要重新授权（ADR-380）', () => {
  it('授权过期优先于连接错误；停用、管理员关闭优先于过期', () => {
    expect(serverStatus(conn({ needsReauth: true, lastError: '授权已过期' }), true)).toBe('reauth')
    expect(serverStatus(conn({ needsReauth: true, enabled: false }), true)).toBe('off')
    expect(serverStatus(conn({ needsReauth: true }), false)).toBe('adminOff')
    expect(serverStatus(conn(), true)).toBe('ok')
  })
})
