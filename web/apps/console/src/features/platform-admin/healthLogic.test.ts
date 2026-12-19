import { describe, expect, it } from 'vitest'
import { healthCards, opsView } from './healthLogic.ts'

describe('healthCards（系统状态页三张健康卡，ADR-248）', () => {
  it('三张卡顺序固定，状态映射为色调，每张都有去处理的链接', () => {
    const cards = healthCards({
      assistant: { status: 'degraded', running: 2, waiting: 1, blocked24h: 25, failed24h: 3, done24h: 40 },
      billing: { status: 'ok', enforced: false, problems: [], notes: ['只计量'] },
      runtime: { status: 'off', enabled: false, reason: '用户隔离运行时未启用' },
    })
    expect(cards.map((c) => c.key)).toEqual(['assistant', 'billing', 'runtime'])
    expect(cards.map((c) => c.tone)).toEqual(['warning', 'success', 'neutral'])
    expect(cards.map((c) => c.link)).toEqual(['/admin/assistant', '/admin/models/billing', '/admin/runtime'])
    expect(cards[0]?.facts).toContainEqual({ key: 'blocked24h', value: 25, tone: 'warning' })
    // 需要关注时给出业务化原因
    expect(cards[0]?.reason).toBe('assistantBlocked')
    expect(cards[2]?.reason).toBe('runtimeOff')
    expect(cards[2]?.detail).toBe('用户隔离运行时未启用')
  })

  it('计费有问题时把问题原文作为说明；运行环境失败时提示近 15 分钟失败数', () => {
    const cards = healthCards({
      assistant: { status: 'off' },
      billing: { status: 'degraded', enforced: true, problems: ['已开启计费拦截，但还没有设置组织预算'] },
      runtime: { status: 'degraded', enabled: true, active: 3, failed15m: 2 },
    })
    expect(cards[0]?.reason).toBe('assistantOff')
    // 24 小时内卡住为 0 时保持中性（无警告语义）
    const blocked0 = cards[0]?.facts.find((f) => f.key === 'blocked24h')
    expect(blocked0).toEqual({ key: 'blocked24h', value: 0 })
    expect(cards[0]?.link).toBe('/admin/models')
    expect(cards[1]?.reason).toBe('billingProblem')
    expect(cards[1]?.detail).toBe('已开启计费拦截，但还没有设置组织预算')
    expect(cards[1]?.facts).toContainEqual({ key: 'mode', value: 'enforced' })
    expect(cards[2]?.reason).toBe('runtimeFailed')
    expect(cards[2]?.facts).toContainEqual({ key: 'failed15m', value: 2 })
  })

  it('运行环境卡显示磁盘配额是硬限制还是软限制（ADR-270），软限制不改变卡片状态', () => {
    const base = {
      assistant: { status: 'ok' as const },
      billing: { status: 'ok' as const, enforced: false },
    }
    const hard = healthCards({
      ...base,
      runtime: { status: 'ok', enabled: true, active: 1, failed15m: 0, diskMode: 'image', diskReason: '硬限制' },
    })
    expect(hard[2]?.facts).toContainEqual({ key: 'disk', value: 'diskHard' })
    expect(hard[2]?.note).toBeUndefined()
    expect(hard[2]?.tone).toBe('success')
    const soft = healthCards({
      ...base,
      runtime: {
        status: 'ok',
        enabled: true,
        active: 1,
        failed15m: 0,
        diskMode: 'measure',
        diskReason: '磁盘配额为软限制（本机不能使用磁盘镜像：缺少 e2fsprogs）',
      },
    })
    expect(soft[2]?.facts).toContainEqual({ key: 'disk', value: 'diskSoft' })
    expect(soft[2]?.note).toBe('diskSoft')
    expect(soft[2]?.tone).toBe('success')
    // 旧后端没有 diskMode：不显示该事实
    const old = healthCards({ ...base, runtime: { status: 'ok', enabled: true, active: 0, failed15m: 0 } })
    expect(old[2]?.facts.map((f) => f.key)).not.toContain('disk')
  })

  it('没有 health 段（旧后端或读取失败）时不显示卡片', () => {
    expect(healthCards(undefined)).toEqual([])
  })
})

describe('opsView（运维检查卡：doctor 检查与最终失败任务，ADR-481）', () => {
  it('检查状态映射色调，整体取最差；失败任务按原顺序', () => {
    const v = opsView({
      checks: [
        { id: 'sandbox_rootfs', name: '沙箱基础镜像存在', status: 'ok', message: '基础镜像 abc' },
        { id: 'disk_space', name: '数据目录磁盘剩余空间', status: 'warning', details: ['数据目录 /var：剩余 1.0 GiB'] },
        { id: 'queue_health', name: '任务队列健康', status: 'info' },
      ],
      failedJobs: [{ id: 'j1', queue: 'import', kind: 'data.import', finishedAt: 't', lastError: '超时' }],
    })
    expect(v?.tone).toBe('warning')
    expect(v?.checks.map((c) => c.tone)).toEqual(['success', 'warning', 'neutral'])
    expect(v?.failedJobs).toHaveLength(1)
  })

  it('有错误时整体为 error；没有检查也没有失败任务时为 success', () => {
    expect(opsView({ checks: [{ id: 'x', name: 'x', status: 'error' }], failedJobs: [] })?.tone).toBe('error')
    expect(opsView({ checks: [], failedJobs: [] })?.tone).toBe('success')
    // 只有失败任务时提示关注
    expect(opsView({ checks: [], failedJobs: [{ id: 'j', queue: 'q', kind: 'k' }] })?.tone).toBe('warning')
  })

  it('旧后端没有 ops 段时不显示', () => {
    expect(opsView(undefined)).toBeUndefined()
  })
})
