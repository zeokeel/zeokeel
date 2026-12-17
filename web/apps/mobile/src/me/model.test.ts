import { describe, expect, it } from 'vitest'
import {
  delegateDraftInput,
  delegateDraftProblem,
  memoryGroups,
  meSettingsEntries,
  passwordProblem,
  toggleChannel,
} from './model.ts'

describe('移动端个人设置（缺口 9，ADR-120 / ADR-121）', () => {
  it('入口：有委托权限时显示审批委托；有本地密码时显示修改密码；通知设置总是显示', () => {
    expect(meSettingsEntries({ canDelegate: true, localPassword: true }).map((e) => e.path)).toEqual([
      '/me/delegate',
      '/me/notification-settings',
      '/me/password',
    ])
    expect(meSettingsEntries({ canDelegate: false, localPassword: false }).map((e) => e.path)).toEqual([
      '/me/notification-settings',
    ])
    // 旧后端没有 localPassword：仍显示（提交时由后端判定）
    expect(meSettingsEntries({ canDelegate: false, localPassword: undefined }).map((e) => e.key)).toEqual([
      'notify',
      'password',
    ])
  })

  it('助理自动执行规则：有 auto_rule.list 能力时在通知设置之后显示（ADR-290）', () => {
    expect(
      meSettingsEntries({ canDelegate: false, localPassword: false, canAutoRules: true }).map((e) => e.path),
    ).toEqual(['/me/notification-settings', '/me/assistant-rules'])
    expect(meSettingsEntries({ canDelegate: false, localPassword: false }).map((e) => e.key)).not.toContain('autoRules')
  })

  it('我的技能：有 platform.skill.mine.list 能力时在记忆之后显示（ADR-336）', () => {
    expect(
      meSettingsEntries({ canDelegate: false, localPassword: false, canMemory: true, canSkills: true }).map(
        (e) => e.path,
      ),
    ).toEqual(['/me/notification-settings', '/me/memory', '/me/skills'])
    expect(meSettingsEntries({ canDelegate: false, localPassword: false }).map((e) => e.key)).not.toContain('skills')
  })

  it('知识库与我的 MCP 连接：按能力在我的技能之后显示（U14，ADR-370）', () => {
    expect(
      meSettingsEntries({ canDelegate: false, localPassword: false, canSkills: true, canKb: true, canMcp: true }).map(
        (e) => e.path,
      ),
    ).toEqual(['/me/notification-settings', '/me/skills', '/assistant/knowledge', '/me/mcp'])
    const none = meSettingsEntries({ canDelegate: false, localPassword: false }).map((e) => e.key)
    expect(none).not.toContain('knowledge')
    expect(none).not.toContain('mcp')
  })

  it('连接器：有 platform.connector.mine 时显示 "连接器"（取代我的 MCP 连接，自定义连接在连接器页里，ADR-386）', () => {
    const e = meSettingsEntries({
      canDelegate: false,
      localPassword: false,
      canSkills: true,
      canConnectors: true,
      canMcp: true,
    })
    expect(e.map((x) => x.path)).toEqual(['/me/notification-settings', '/me/skills', '/me/connectors'])
    expect(e.find((x) => x.key === 'connectors')?.label).toBe('mobileMe.connectors')
  })

  it('助理记得什么：有 platform.agent.memory.list 能力时显示（ADR-345）', () => {
    expect(
      meSettingsEntries({ canDelegate: false, localPassword: false, canAutoRules: true, canMemory: true }).map(
        (e) => e.path,
      ),
    ).toEqual(['/me/notification-settings', '/me/assistant-rules', '/me/memory'])
    expect(meSettingsEntries({ canDelegate: false, localPassword: false }).map((e) => e.key)).not.toContain('memory')
  })

  it('修改密码的前端检查：必填、至少 10 位、两次一致、不能与原密码相同', () => {
    expect(passwordProblem({ current: '', next: 'a'.repeat(10), confirm: 'a'.repeat(10) })).toBe('required')
    expect(passwordProblem({ current: 'old-password', next: 'short', confirm: 'short' })).toBe('short')
    expect(passwordProblem({ current: 'old-password', next: 'new-password-1', confirm: 'new-password-2' })).toBe(
      'mismatch',
    )
    expect(passwordProblem({ current: 'same-password', next: 'same-password', confirm: 'same-password' })).toBe('same')
    expect(
      passwordProblem({ current: 'old-password', next: 'new-password-1', confirm: 'new-password-1' }),
    ).toBeUndefined()
  })

  it('通知渠道开关：只提交这一类', () => {
    const items = [
      { kind: 'approval' as const, channels: ['email' as const], custom: false },
      { kind: 'system' as const, channels: [], custom: true },
    ]
    expect(toggleChannel(items, 'approval', 'im', true)).toEqual({
      items: [{ kind: 'approval', channels: ['email', 'im'] }],
    })
    expect(toggleChannel(items, 'approval', 'email', false)).toEqual({ items: [{ kind: 'approval', channels: [] }] })
  })

  it('新建委托：检查受托人、期间与本人', () => {
    const start = new Date('2026-12-20T00:00:00Z')
    const end = new Date('2026-12-27T00:00:00Z')
    expect(delegateDraftProblem({ start, end }, 'me')).toBe('delegate')
    expect(delegateDraftProblem({ delegateId: 'me', start, end }, 'me')).toBe('self')
    expect(delegateDraftProblem({ delegateId: 'u2', start: end, end: start }, 'me')).toBe('range')
    expect(delegateDraftProblem({ delegateId: 'u2', start }, 'me')).toBe('range')
    expect(delegateDraftProblem({ delegateId: 'u2', start, end }, 'me')).toBeUndefined()
    expect(delegateDraftInput({ delegateId: 'u2', start, end, reason: ' 年假 ' })).toEqual({
      delegateId: 'u2',
      startsAt: '2026-12-20T00:00:00.000Z',
      endsAt: '2026-12-27T00:00:00.000Z',
      reason: '年假',
    })
    expect(delegateDraftInput({ delegateId: 'u2', start, end, reason: ' ' })).not.toHaveProperty('reason')
  })
})

describe('手机端记忆页分组（ADR-345）', () => {
  it('按更新时间分为今天 / 最近 7 天 / 更早；空组省略', () => {
    const now = new Date(2026, 11, 16, 15)
    const it = (id: string, d: number) =>
      ({
        id,
        kind: 'fact',
        content: id,
        source: 'user',
        createdAt: '',
        updatedAt: new Date(2026, 11, d, 9).toISOString(),
      }) as const
    expect(
      memoryGroups([it('a', 16), it('b', 12), it('c', 2)], now).map((g) => [g.key, g.items.map((x) => x.id)]),
    ).toEqual([
      ['today', ['a']],
      ['week', ['b']],
      ['earlier', ['c']],
    ])
    expect(memoryGroups([], now)).toEqual([])
  })
})
