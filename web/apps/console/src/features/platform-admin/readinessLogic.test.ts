import { describe, expect, it } from 'vitest'
import {
  billingEnableCheck,
  type ReadinessOutput,
  readinessHref,
  readinessState,
  readinessSummary,
  readinessTone,
} from './readinessLogic.ts'

const out = (items: ReadinessOutput['items'], billingMode: ReadinessOutput['billingMode'] = 'metering') => ({
  ready: !items.some((i) => i.blocking),
  billingMode,
  items,
})

describe('就绪清单（ADR-209）', () => {
  it('结论：阻塞项数量决定「可以使用 / 还差 N 项」', () => {
    expect(readinessSummary(out([{ key: 'model', status: 'ok', blocking: false, facts: {} }]))).toEqual({
      ready: true,
      blocking: 0,
      optional: 0,
    })
    const s = readinessSummary(
      out([
        { key: 'model', status: 'todo', blocking: true, facts: {} },
        { key: 'assistant_enabled', status: 'todo', blocking: true, facts: {} },
        { key: 'runtime', status: 'off', blocking: false, facts: {} },
        { key: 'price', status: 'warn', blocking: false, facts: {} },
      ]),
    )
    expect(s).toEqual({ ready: false, blocking: 2, optional: 1 })
    // 必需项已就绪（blocking 只表示「是否必需」）不计入「还差」
    expect(
      readinessSummary(
        out([
          { key: 'assistant_enabled', status: 'ok', blocking: true, facts: {} },
          { key: 'model', status: 'todo', blocking: true, facts: {} },
        ]),
      ),
    ).toEqual({ ready: false, blocking: 1, optional: 0 })
  })

  it('状态 → 色调', () => {
    expect(readinessTone({ status: 'ok', blocking: false })).toBe('success')
    expect(readinessTone({ status: 'todo', blocking: true })).toBe('error')
    expect(readinessTone({ status: 'todo', blocking: false })).toBe('warning')
    expect(readinessTone({ status: 'warn', blocking: false })).toBe('warning')
    expect(readinessTone({ status: 'off', blocking: false })).toBe('neutral')
    expect(readinessTone({ status: 'info', blocking: false })).toBe('processing')
  })

  it('状态标签表达状态（不再显示「说明」）：未配置 / 已配置 / 只计量 / 暂不生效 / 无需配置（ADR-218）', () => {
    const i = (key: string, status: ReadinessOutput['items'][number]['status'], facts = {}, blocking = false) => ({
      key,
      status,
      blocking,
      facts,
    })
    const st = (item: ReturnType<typeof i>, mode: ReadinessOutput['billingMode'] = 'metering') =>
      readinessState(item, mode)
    expect(st(i('model', 'ok'))).toEqual({ label: 'ok', tone: 'success' })
    expect(st(i('model', 'todo', {}, true))).toEqual({ label: 'todo', tone: 'error' })
    expect(st(i('runtime', 'off'))).toEqual({ label: 'off', tone: 'neutral' })
    expect(st(i('runtime', 'warn'))).toEqual({ label: 'warn', tone: 'warning' })
    expect(st(i('price', 'info', { missingModels: ['m1'] }))).toEqual({ label: 'notConfigured', tone: 'warning' })
    expect(st(i('billing', 'info'))).toEqual({ label: 'meteringOnly', tone: 'neutral' })
    expect(st(i('billing', 'info'), 'enforcing')).toEqual({ label: 'enforcing', tone: 'success' })
    expect(st(i('budget', 'info'))).toEqual({ label: 'inactive', tone: 'neutral' })
    expect(st(i('skills', 'info', { enabled: 0 }))).toEqual({ label: 'notConfigured', tone: 'neutral' })
    expect(st(i('skills', 'info', { enabled: 2 }))).toEqual({ label: 'configured', tone: 'success' })
    expect(st(i('mcp', 'info', { grants: 0 }))).toEqual({ label: 'noNeed', tone: 'success' })
    expect(st(i('mcp', 'info', { grants: 3 }))).toEqual({ label: 'configured', tone: 'success' })
    expect(st(i('suspended', 'info', { count: 0 }))).toEqual({ label: 'none', tone: 'success' })
    expect(st(i('suspended', 'info', { count: 2 }))).toEqual({ label: 'hasSuspended', tone: 'warning' })
    expect(st(i('future', 'info'))).toEqual({ label: 'optional', tone: 'neutral' })
  })

  it('每一项都有去处（不留死路）；缺价目时预填第一个缺价目的模型', () => {
    for (const key of [
      'assistant_enabled',
      'model',
      'billing',
      'budget',
      'runtime',
      'browser',
      'skills',
      'mcp',
      'suspended',
    ]) {
      expect(readinessHref({ key, status: 'todo', blocking: false, facts: {} })).toMatch(/^\/admin\//)
    }
    expect(
      readinessHref({ key: 'price', status: 'todo', blocking: true, facts: { missingModels: ['qwen max'] } }),
    ).toBe('/admin/models/billing?tab=prices&model=qwen%20max')
    expect(readinessHref({ key: 'price', status: 'ok', blocking: false, facts: {} })).toBe(
      '/admin/models/billing?tab=prices',
    )
  })

  it('开启计费前检查：缺价目或组织没有可用额度时不能开启', () => {
    const base = [
      { key: 'price', status: 'ok' as const, blocking: false, facts: {} },
      { key: 'budget', status: 'info' as const, blocking: false, facts: { orgAvailable: 1000 } },
    ]
    expect(billingEnableCheck(out(base))).toEqual({ canEnable: true, problems: [] })
    const noPrice = billingEnableCheck(
      out([
        { key: 'price', status: 'warn', blocking: false, facts: { missingModels: ['m1'] } },
        { key: 'budget', status: 'info', blocking: false, facts: {} },
      ]),
    )
    expect(noPrice.canEnable).toBe(false)
    expect(noPrice.problems.map((p) => p.key)).toEqual(['price', 'budget'])
    const zero = billingEnableCheck(
      out([
        { key: 'price', status: 'ok', blocking: false, facts: {} },
        { key: 'budget', status: 'info', blocking: false, facts: { orgAvailable: 0 } },
      ]),
    )
    expect(zero.problems.map((p) => p.key)).toEqual(['budget'])
  })
})
