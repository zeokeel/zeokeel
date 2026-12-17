import { describe, expect, it } from 'vitest'
import { formatRemaining, mergeDecision, outcomeOf, remainingSeconds, toConfirmationView } from './confirmation.ts'

// 真实后端 platform.confirmation.view 的输出（internal/platform/confirmations.go confirmationView）
const raw = {
  app: '',
  args: { key: 'hr', name: '人事', extra: 1 },
  capabilityId: 'platform.app.create',
  clientId: 'web-console',
  clientName: '平台界面',
  createdAt: '2026-12-11T12:24:16+08:00',
  expiresAt: '2026-12-11T12:34:16+08:00',
  id: 'c1',
  inputSchema: {
    type: 'object',
    properties: {
      key: { type: 'string', description: '应用 key' },
      name: { type: 'string', title: '名称' },
      template: { type: 'string' },
    },
  },
  reauthRequired: false,
  requiresReauth: false,
  risk: 'high',
  status: 'pending',
  title: '新建应用',
}

describe('toConfirmationView：后端确认详情 → 确认页结构', () => {
  it('能力标题、应用、客户端、风险', () => {
    const v = toConfirmationView(raw)
    expect(v.capabilityTitle).toBe('新建应用')
    expect(v.appTitle).toBeUndefined()
    expect(v.clientName).toBe('平台界面')
    expect(v.risk).toBe('high')
    expect(v.status).toBe('pending')
    expect(v.reauthRequired).toBe(false)
    expect(toConfirmationView({ ...raw, app: 'crm' }).appTitle).toBe('crm')
  })

  it('冻结参数按输入 Schema 的属性顺序展开，显示名取 title，没有时用字段名；带上 Schema 说明（ADR-373）', () => {
    expect(toConfirmationView(raw).params).toEqual([
      { name: 'key', title: 'key', value: 'hr', description: '应用 key' },
      { name: 'name', title: '名称', value: '人事' },
      { name: 'extra', title: 'extra', value: 1 },
    ])
  })

  it('没有 inputSchema、args 缺失时不报错', () => {
    const v = toConfirmationView({ id: 'c', status: 'expired', capabilityId: 'a.b', risk: 'low', expiresAt: 'x' })
    expect(v.params).toEqual([])
    expect(v.capabilityTitle).toBe('a.b')
  })

  it('已是确认页结构（params 数组）时原样保留', () => {
    const v = toConfirmationView({ ...raw, capabilityTitle: 'T', params: [{ name: 'a', title: 'A', value: 1 }] })
    expect(v.params).toEqual([{ name: 'a', title: 'A', value: 1 }])
    expect(v.capabilityTitle).toBe('T')
  })
})

describe('确认倒计时与结果归类', () => {
  const now = new Date('2026-12-10T10:00:00Z')
  it('remainingSeconds：向下取整，不小于 0；非法时间按已过期', () => {
    expect(remainingSeconds('2026-12-10T10:09:59.900Z', now)).toBe(599)
    expect(remainingSeconds('2026-12-10T10:01:30.900Z', now)).toBe(90)
    expect(remainingSeconds('2026-12-10T09:59:00Z', now)).toBe(0)
    expect(remainingSeconds('garbage', now)).toBe(0)
  })
  it('formatRemaining：mm:ss，一小时以上为 h:mm:ss', () => {
    expect(formatRemaining(0)).toBe('00:00')
    expect(formatRemaining(61)).toBe('01:01')
    expect(formatRemaining(599)).toBe('09:59')
    expect(formatRemaining(3599)).toBe('59:59')
    expect(formatRemaining(28_593)).toBe('7:56:33')
  })
  it('outcomeOf：只转换最终状态', () => {
    const v = toConfirmationView({ id: 'c', status: 'pending', capabilityId: 'a.b', risk: 'low', expiresAt: 'x' })
    expect(outcomeOf(v)).toBeUndefined()
    expect(outcomeOf({ ...v, status: 'approved' })).toBeUndefined()
    expect(outcomeOf({ ...v, status: 'executed', result: { id: 1 } })).toEqual({
      status: 'executed',
      result: { id: 1 },
    })
    expect(outcomeOf({ ...v, status: 'rejected' })).toEqual({ status: 'rejected' })
    const error = { code: 'internal' as const, message: 'x', retryable: false }
    expect(outcomeOf({ ...v, status: 'failed', error })).toEqual({ status: 'failed', error })
  })
})

describe('toConfirmationView：面向业务用户的摘要与技术详情（第 12.4 节，ADR-040）', () => {
  const publish = {
    ...raw,
    capabilityId: 'crm.dsl.publish',
    title: '发布 DSL',
    args: { contentHash: '2ebbebe5aa', note: 'x' },
    inputSchema: {
      type: 'object',
      properties: {
        contentHash: { type: 'string', 'x-zeokeel-internal': true },
        note: { type: 'string', title: '备注' },
      },
    },
    preview:
      '本次发布：新增 1 个字段，不影响已有数据。\n\n迁移计划（应用 crm）\n  [switch（切换并发布），事务 1]\n    #1 publish',
  }

  it('预览第一段为摘要，其余为技术详情', () => {
    const v = toConfirmationView(publish)
    expect(v.summary).toBe('本次发布：新增 1 个字段，不影响已有数据。')
    expect(v.details).toBe('迁移计划（应用 crm）\n  [switch（切换并发布），事务 1]\n    #1 publish')
  })

  it('只有一段的预览整体作为摘要，没有技术详情', () => {
    const v = toConfirmationView({ ...raw, preview: '将删除 1 条记录' })
    expect(v.summary).toBe('将删除 1 条记录')
    expect(v.details).toBeUndefined()
  })

  it('输入 Schema 标记为内部的参数（x-zeokeel-internal）不进入参数表，归入技术详情', () => {
    const v = toConfirmationView(publish)
    expect(v.params).toEqual([{ name: 'note', title: '备注', value: 'x' }])
    expect(v.internalParams).toEqual([{ name: 'contentHash', title: 'contentHash', value: '2ebbebe5aa' }])
  })

  it('没有 Schema 时按名称识别常见的内部参数（哈希、幂等键）', () => {
    const v = toConfirmationView({ ...raw, inputSchema: undefined, args: { ifContentHash: 'h', name: 'n' } })
    expect(v.params.map((p) => p.name)).toEqual(['name'])
    expect(v.internalParams?.map((p) => p.name)).toEqual(['ifContentHash'])
  })

  it('行版本（row_version，乐观锁）是技术参数，不进入员工看到的参数表', () => {
    const v = toConfirmationView({ ...raw, inputSchema: undefined, args: { id: 'r1', row_version: 3, stage: 'won' } })
    expect(v.params.map((p) => p.name)).toEqual(['id', 'stage'])
    expect(v.internalParams?.map((p) => p.name)).toEqual(['row_version'])
  })
})

describe('mergeDecision：decide 只返回 {id, status, result?, error?}', () => {
  it('合并到已加载的详情，不丢失标题与参数', () => {
    const v = toConfirmationView(raw)
    const m = mergeDecision(v, { id: 'c1', status: 'executed', result: { jobId: 'j' } })
    expect(m.capabilityTitle).toBe('新建应用')
    expect(m.params).toHaveLength(3)
    expect(m.status).toBe('executed')
    expect(m.result).toEqual({ jobId: 'j' })
  })
})
