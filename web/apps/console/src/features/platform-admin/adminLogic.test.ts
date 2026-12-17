import { describe, expect, it } from 'vitest'
import {
  auditArgs,
  canCancelJob,
  canRetryJob,
  idpConfigTemplate,
  idpInput,
  jobOptionalColumns,
  jobPercent,
  oauthClientInput,
  overallStatus,
  parseJsonObject,
  policyInput,
} from './adminLogic.ts'

describe('平台管理页面的纯逻辑', () => {
  it('parseJsonObject：只接受 JSON 对象', () => {
    expect(parseJsonObject('{"issuer":"https://x"}')).toEqual({ ok: true, value: { issuer: 'https://x' } })
    expect(parseJsonObject('')).toEqual({ ok: true, value: {} })
    expect(parseJsonObject('[1]').ok).toBe(false)
    expect(parseJsonObject('{x').ok).toBe(false)
  })

  it('auditArgs：去掉空条件，时间范围转为 from/to', () => {
    expect(auditArgs({ app: ' ', capabilityId: 'crm.x.create' }, 50)).toEqual({
      capabilityId: 'crm.x.create',
      limit: 50,
    })
    expect(
      auditArgs({ app: 'crm', range: ['2026-01-01T00:00:00.000Z', '2026-01-02T00:00:00.000Z'] }, 20, 'c1'),
    ).toEqual({ app: 'crm', from: '2026-01-01T00:00:00.000Z', to: '2026-01-02T00:00:00.000Z', limit: 20, cursor: 'c1' })
  })

  it('任务：失败或取消的可重试；排队与执行中的可取消', () => {
    expect(canRetryJob('failed')).toBe(true)
    expect(canRetryJob('cancelled')).toBe(true)
    expect(canRetryJob('succeeded')).toBe(false)
    expect(canCancelJob('queued')).toBe(true)
    expect(canCancelJob('running')).toBe(true)
    expect(canCancelJob('failed')).toBe(false)
  })

  it('系统状态：至少一个存活的 api 与 worker 实例才可用；部分失联或 24 小时内有失败任务为 degraded', () => {
    const base = { checkedAt: 't', database: { serverVersion: '19', schemaVersion: 1 }, apps: {} }
    const alive = { id: 'i', hostname: 'h', alive: true, roles: ['api', 'worker'] }
    const dead = { ...alive, id: 'd', alive: false }
    expect(overallStatus({ ...base, instances: [alive], jobs: [] })).toBe('ok')
    expect(overallStatus({ ...base, instances: [{ id: 'x', hostname: 'h', alive: true }], jobs: [] })).toBe('ok')
    expect(overallStatus({ ...base, instances: [alive], jobs: [{ queue: 'q', failed24h: 1 }] })).toBe('degraded')
    expect(overallStatus({ ...base, instances: [alive, dead], jobs: [] })).toBe('degraded')
    expect(overallStatus({ ...base, instances: [dead], jobs: [] })).toBe('down')
    expect(overallStatus({ ...base, instances: [], jobs: [] })).toBe('down')
    const api = { ...alive, id: 'a', roles: ['api'] }
    const worker = { ...alive, id: 'w', roles: ['worker'] }
    expect(overallStatus({ ...base, instances: [api], jobs: [] })).toBe('down')
    expect(overallStatus({ ...base, instances: [api, worker], jobs: [] })).toBe('ok')
    expect(overallStatus({ ...base, instances: [api, { ...worker, alive: false }], jobs: [] })).toBe('down')
  })

  it('jobOptionalColumns：没有任何进度或可执行操作时隐藏 "进度" / "操作" 列（不留两整列空白）', () => {
    const done = { id: '1', kind: 'migration.run', status: 'succeeded', createdAt: '' }
    expect(jobOptionalColumns([done, done])).toEqual({ progress: false, actions: false })
    expect(jobOptionalColumns([done, { ...done, status: 'running', progress: { done: 1, total: 4 } }])).toEqual({
      progress: true,
      actions: true,
    })
    expect(jobOptionalColumns([{ ...done, status: 'failed' }]).actions).toBe(true)
    expect(jobOptionalColumns([{ ...done, kind: 'app.export' }]).actions).toBe(true)
  })

  it('jobPercent：数字或 {done,total} / {percent}', () => {
    expect(jobPercent(0.5)).toBe(50)
    expect(jobPercent(30)).toBe(30)
    expect(jobPercent({ done: 1, total: 4 })).toBe(25)
    expect(jobPercent({ percent: 80 })).toBe(80)
    expect(jobPercent({ rows: 3 })).toBeUndefined()
    expect(jobPercent(null)).toBeUndefined()
  })

  it('idpInput：密钥单独提交；编辑时留空表示不修改，kind 只在新建时提交', () => {
    expect(
      idpInput('new', { name: 'SSO', kind: 'oidc', enabled: true, secret: 's1' }, { issuer: 'https://x' }),
    ).toEqual({
      name: 'SSO',
      kind: 'oidc',
      enabled: true,
      config: { issuer: 'https://x' },
      secret: 's1',
    })
    expect(idpInput('i1', { name: 'SSO', kind: 'oidc', enabled: false, secret: '' }, {})).toEqual({
      id: 'i1',
      name: 'SSO',
      enabled: false,
      config: {},
    })
  })

  it('oauthClientInput：服务账号与已注册客户端', () => {
    expect(oauthClientInput({ name: '同步', kind: 'service', jwks: '' })).toEqual({ name: '同步', kind: 'service' })
    expect(oauthClientInput({ name: '同步', kind: 'service', jwks: '{"keys":[{"kty":"EC"}]}' })).toEqual({
      name: '同步',
      kind: 'service',
      jwks: { keys: [{ kty: 'EC' }] },
    })
    expect(
      oauthClientInput({
        name: '工具',
        kind: 'registered',
        redirectUris: 'https://a/cb\n https://b/cb ',
        confidential: true,
      }),
    ).toEqual({ name: '工具', kind: 'registered', redirectUris: ['https://a/cb', 'https://b/cb'], confidential: true })
  })

  it('policyInput：apps 为空时不限制应用', () => {
    expect(policyInput('c1', { apps: [], maxStage: 'readonly' })).toEqual({
      clientId: 'c1',
      policy: { maxStage: 'readonly' },
    })
    expect(policyInput('c1', { apps: ['crm'], maxStage: 'write' })).toEqual({
      clientId: 'c1',
      policy: { apps: ['crm'], maxStage: 'write' },
    })
    expect(policyInput('c1', null)).toEqual({ clientId: 'c1', policy: null })
  })

  it('idpConfigTemplate：新建时的配置模板（字段同后端 platform/idpconfig.go）', () => {
    expect(idpConfigTemplate('oidc')).toEqual({
      issuer: '',
      clientId: '',
      scopes: ['openid', 'profile', 'email'],
      claims: { subject: 'sub' },
    })
    expect(idpConfigTemplate('ldap')).toEqual({
      url: '',
      baseDn: '',
      bindDn: '',
      userFilter: '(&(objectClass=person)(uid={username}))',
      attributes: {},
    })
  })
})
