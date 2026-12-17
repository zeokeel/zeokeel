import { describe, expect, it } from 'vitest'
import {
  autoRuleReasonKey,
  createAutoRule,
  getAutoRuleOptions,
  getAutoRulePolicy,
  listAutoRuleHits,
  listAutoRules,
  revokeAutoRule,
  setAutoRulePolicy,
} from './autoRule.ts'
import type { createApiClient } from './client.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fakeClient(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

describe('助理 "总是允许" 规则（ADR-265）', () => {
  it('options / create / list / revoke / hits 的能力与参数', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.auto_rule.options': () => ({
        eligible: true,
        scopes: [{ scope: 'object', label: '客户关系管理 · 新建/修改客户', covers: ['新建客户', '修改客户'] }],
        days: [30, 90, 180, 365],
        defaultDays: 90,
      }),
      'platform.assistant.auto_rule.create': () => ({
        id: 'r1',
        scope: 'object',
        label: 'x',
        covers: [],
        extended: false,
      }),
      'platform.assistant.auto_rule.list': () => ({ items: [], policy: { enabled: true, maxRisk: 'medium' } }),
      'platform.assistant.auto_rule.revoke': () => ({ ruleId: 'r1', revoked: true }),
      'platform.assistant.auto_rule.hits': () => ({ items: [{ at: '2026-12-15T08:00:00Z', title: '新建客户' }] }),
    })
    const o = await getAutoRuleOptions(client, 'c1')
    expect(o.eligible).toBe(true)
    expect(o.defaultDays).toBe(90)
    await createAutoRule(client, { confirmationId: 'c1', scope: 'object', days: 90 }, { idempotencyKey: 'k' })
    const l = await listAutoRules(client)
    expect(l.policy.maxRisk).toBe('medium')
    expect(await revokeAutoRule(client, 'r1', { idempotencyKey: 'k2' })).toEqual({ ruleId: 'r1', revoked: true })
    const h = await listAutoRuleHits(client, 'r1')
    expect(h.items[0]?.title).toBe('新建客户')
    expect(calls.map((c) => [c.cap, c.args])).toEqual([
      ['platform.assistant.auto_rule.options', { confirmationId: 'c1' }],
      ['platform.assistant.auto_rule.create', { confirmationId: 'c1', scope: 'object', days: 90 }],
      ['platform.assistant.auto_rule.list', {}],
      ['platform.assistant.auto_rule.revoke', { ruleId: 'r1' }],
      ['platform.assistant.auto_rule.hits', { ruleId: 'r1' }],
    ])
    expect(calls[1]?.opts).toMatchObject({ idempotencyKey: 'k' })
    expect(calls[3]?.opts).toMatchObject({ idempotencyKey: 'k2' })
  })

  it('管理员策略 get / set', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.auto_rule.policy.get': () => ({ enabled: true, maxRisk: 'medium', activeRules: 3, users: 2 }),
      'platform.assistant.auto_rule.policy.set': (a) => ({
        enabled: a?.enabled ?? true,
        maxRisk: a?.maxRisk ?? 'medium',
      }),
    })
    expect((await getAutoRulePolicy(client)).activeRules).toBe(3)
    expect(await setAutoRulePolicy(client, { maxRisk: 'low' })).toEqual({ enabled: true, maxRisk: 'low' })
    expect(calls[1]?.args).toEqual({ maxRisk: 'low' })
  })

  it('不可设规则的原因归类为文案键', () => {
    expect(autoRuleReasonKey('risk')).toBe('risk')
    expect(autoRuleReasonKey('disabled')).toBe('disabled')
    expect(autoRuleReasonKey('verb')).toBe('always_confirm')
    expect(autoRuleReasonKey('confirm')).toBe('always_confirm')
    expect(autoRuleReasonKey(undefined)).toBe('other')
    expect(autoRuleReasonKey('whatever')).toBe('other')
  })
})
