import type { LoginSession } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { LoginSessionsView } from './LoginSessions.tsx'
import { otherSessionCount, sessionDevice } from './loginSessions.ts'

const s = (o: Partial<LoginSession>): LoginSession => ({
  id: 'x',
  browser: 'Chrome',
  os: 'Windows',
  deviceType: 'desktop',
  ipKind: 'private',
  ip: '10.0.0.8',
  createdAt: '2026-12-14T08:00:00Z',
  lastSeenAt: '2026-12-15T08:00:00Z',
  authMethods: ['pwd'],
  ...o,
})

describe('登录设备（ADR-292）', () => {
  it('设备名：浏览器 · 系统；客户端应用不重复', () => {
    expect(sessionDevice(s({}))).toBe('Chrome · Windows')
    expect(sessionDevice(s({ browser: '企业微信', os: 'iOS', deviceType: 'mobile' }))).toBe('企业微信 · iOS')
    expect(sessionDevice(s({ browser: '其他', os: '未知系统', deviceType: 'app' }))).toBe('其他')
  })
  it('其他设备数不含当前设备', () => {
    expect(otherSessionCount([s({ id: 'a', current: true }), s({ id: 'b' }), s({ id: 'c' })])).toBe(2)
    expect(otherSessionCount([s({ id: 'a', current: true })])).toBe(0)
  })
  it('本人视图：当前设备有标记、不能单独下线；有其他设备时显示 "退出其他所有设备"', async () => {
    const html = await renderHtml(
      <LoginSessionsView
        mode="me"
        sessions={[
          s({ id: 'a', current: true }),
          s({ id: 'b', browser: 'Safari', os: 'macOS', ipKind: 'public', ip: '203.0.113.9' }),
        ]}
        busy={false}
        onRevoke={() => {}}
        onRevokeAll={() => {}}
      />,
    )
    expect(html).toContain('当前设备')
    expect(html).toContain('Safari · macOS')
    expect(html).toContain('203.0.113.9（公网）')
    expect(html).toContain('10.0.0.8（内网）')
    expect(html).toContain('退出其他所有设备')
    expect(html.match(/data-action="session-revoke"/g)?.length).toBe(1)
  })
  it('只有当前设备时不显示 "退出其他所有设备"', async () => {
    const html = await renderHtml(
      <LoginSessionsView
        mode="me"
        sessions={[s({ id: 'a', current: true })]}
        busy={false}
        onRevoke={() => {}}
        onRevokeAll={() => {}}
      />,
    )
    expect(html).not.toContain('退出其他所有设备')
  })
  it('管理员视图：每个会话都能下线，另有 "全部下线"', async () => {
    const html = await renderHtml(
      <LoginSessionsView
        mode="admin"
        sessions={[s({ id: 'a' }), s({ id: 'b' })]}
        busy={false}
        onRevoke={() => {}}
        onRevokeAll={() => {}}
      />,
    )
    expect(html.match(/data-action="session-revoke"/g)?.length).toBe(2)
    expect(html).toContain('全部下线')
    expect(html).not.toContain('当前设备')
  })
  it('没有会话时显示空状态', async () => {
    const html = await renderHtml(
      <LoginSessionsView mode="admin" sessions={[]} busy={false} onRevoke={() => {}} onRevokeAll={() => {}} />,
    )
    expect(html).toContain('没有登录中的设备')
  })
})
