import { describe, expect, it } from 'vitest'
import {
  appMcpSettings,
  clientPoliciesFor,
  driftActions,
  effectiveStage,
  isSecretName,
  trashExpired,
} from './adminLogic.ts'

describe('应用管理的纯逻辑', () => {
  it('trashExpired：purgeAfter 已过', () => {
    const now = new Date('2026-06-01T00:00:00Z')
    expect(trashExpired('2026-05-31T00:00:00Z', now)).toBe(true)
    expect(trashExpired('2026-06-02T00:00:00Z', now)).toBe(false)
  })

  it('driftActions：无差异时都不可用；有阻止性差异时只能修复', () => {
    expect(driftActions({ snapshotNo: 1, differences: [], blocking: false, text: '' })).toEqual({
      accept: false,
      repair: false,
    })
    const d = { kind: 'different', object: 'o', name: 'ix', blocking: false }
    expect(driftActions({ snapshotNo: 1, differences: [d], blocking: false, text: '' })).toEqual({
      accept: true,
      repair: true,
    })
    expect(
      driftActions({
        snapshotNo: 1,
        differences: [{ ...d, kind: 'missing', blocking: true }],
        blocking: true,
        text: '',
      }),
    ).toEqual({
      accept: false,
      repair: true,
    })
  })

  it('isSecretName：api_name 规则（小写字母开头，下划线分隔，≤ 48，第 00 章）', () => {
    expect(isSecretName('webhook_key')).toBe(true)
    expect(isSecretName('k2')).toBe(true)
    expect(isSecretName('1abc')).toBe(false)
    expect(isSecretName('a-b')).toBe(false)
    expect(isSecretName('Webhook')).toBe(false)
    expect(isSecretName('a__b')).toBe(false)
    expect(isSecretName('a_')).toBe(false)
    expect(isSecretName('a'.repeat(48))).toBe(true)
    expect(isSecretName('a'.repeat(49))).toBe(false)
  })

  it('appMcpSettings：在 dsl.get 的 content 中找到 Application 资源的 spec.mcp', () => {
    expect(
      appMcpSettings({
        resources: [
          { kind: 'Object', spec: {} },
          { kind: 'Application', spec: { mcp: { stage: 'write' } } },
        ],
      }),
    ).toEqual({ stage: 'write' })
    expect(appMcpSettings({ Application: { crm: { kind: 'Application', spec: {} } } })).toEqual({ stage: 'readonly' })
    expect(appMcpSettings({})).toBeUndefined()
  })

  it('effectiveStage = min(应用 stage, 客户端策略 stage)', () => {
    expect(effectiveStage('write', 'readonly')).toBe('readonly')
    expect(effectiveStage('readonly', 'write')).toBe('readonly')
    expect(effectiveStage('write_confirm', undefined)).toBe('write_confirm')
  })

  it('clientPoliciesFor：mcp.client_policy 中适用于本应用的项（apps 为空表示全部应用）', () => {
    const p = {
      c1: { maxStage: 'readonly' },
      c2: { apps: ['hr'], maxStage: 'write' },
      c3: { apps: ['crm'], maxStage: 'off' },
    }
    expect(clientPoliciesFor(p, 'crm')).toEqual([
      { clientId: 'c1', maxStage: 'readonly' },
      { clientId: 'c3', maxStage: 'off' },
    ])
    expect(clientPoliciesFor(null, 'crm')).toEqual([])
  })
})
