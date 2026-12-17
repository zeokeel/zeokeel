import type { AppUsageOutput } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AppUsageView } from './AppUsagePanel.tsx'
import { barHeights, failurePct, hasAnyUsage, trendOf } from './appUsage.ts'

const days = <T extends object>(n: number, f: (i: number) => T): (T & { date: string })[] =>
  Array.from({ length: n }, (_, i) => ({ date: `2026-11-${String(i + 1).padStart(2, '0')}`, ...f(i) }))

const full: AppUsageOutput = {
  app: 'crm',
  generatedAt: '2026-12-15T08:00:00Z',
  sections: ['activity', 'roles', 'approvals', 'data', 'assistant', 'errors'],
  activity: { active7: 12, active30: 20, prevActive7: 8, daily: days(30, (i) => ({ users: i % 5, calls: i })) },
  roles: [
    { id: 'owner', title: '应用负责人', level: 'owner', members: 1 },
    { id: 'sales', name: 'sales', title: '销售', level: 'business', members: 8 },
  ],
  approvals: {
    open: 3,
    overdue: 1,
    oldest: [{ title: '报价单审批', assignee: '王经理', since: '2026-12-01T08:00:00Z', overdue: true }],
  },
  data: {
    new30: 40,
    objects: [
      { name: 'customer', title: '客户', total: 320, new7: 6, new30: 40, daily: days(30, () => ({ count: 1 })) },
    ],
  },
  assistant: {
    calls30: 50,
    failed30: 5,
    failureRate: 0.1,
    users30: 4,
    daily: days(30, () => ({ calls: 1, failed: 0 })),
  },
  errors: {
    count7: 7,
    items: [
      {
        capability: 'crm.quote.submit',
        title: '提交报价单',
        code: 'validation_failed',
        kind: 'user',
        count: 5,
        lastAt: '2026-12-14T08:00:00Z',
      },
      {
        capability: 'crm.customer.import',
        title: '导入客户',
        code: 'internal',
        kind: 'system',
        count: 2,
        lastAt: '2026-12-14T09:00:00Z',
      },
    ],
  },
}

describe('应用使用情况（ADR-291）', () => {
  it('活跃趋势：与上 7 天比较', () => {
    expect(trendOf(12, 8)).toEqual({ delta: 4, pct: 50 })
    expect(trendOf(5, 0)).toEqual({ delta: 5, pct: undefined })
    expect(trendOf(0, 0)).toEqual({ delta: 0, pct: undefined })
  })
  it('失败率取整到 0.1%', () => {
    expect(failurePct(0.1234)).toBe('12.3%')
    expect(failurePct(0)).toBe('0%')
  })
  it('柱高按最大值归一，至少 1 像素可见非零值', () => {
    expect(barHeights([0, 5, 10], 20)).toEqual([0, 10, 20])
    expect(barHeights([0, 1, 1000], 20)[1]).toBe(1)
    expect(barHeights([0, 0], 20)).toEqual([0, 0])
  })
  it('没有任何使用时 hasAnyUsage 为 false', () => {
    expect(hasAnyUsage(full)).toBe(true)
    expect(
      hasAnyUsage({
        ...full,
        activity: { active7: 0, active30: 0, prevActive7: 0, daily: [] },
        data: { new30: 0, objects: [] },
        approvals: { open: 0, overdue: 0, oldest: [] },
      }),
    ).toBe(
      true, // 仍有助理调用
    )
    expect(
      hasAnyUsage({
        app: 'x',
        generatedAt: '',
        sections: ['activity'],
        activity: { active7: 0, active30: 0, prevActive7: 0, daily: [] },
      }),
    ).toBe(false)
  })
  it('负责人看到全部部分', async () => {
    const html = await renderHtml(<AppUsageView data={full} app="crm" />)
    for (const s of [
      '近 7 天活跃',
      '12',
      '近 30 天活跃',
      '卡住的审批',
      '报价单审批',
      '王经理',
      '已超时',
      '数据增长',
      '客户',
      '320',
      '助理调用',
      '10%',
      '最近错误',
      '提交报价单',
      '填写问题',
      '系统问题',
      '各角色人数',
      '销售',
    ]) {
      expect(html, s).toContain(s)
    }
  })
  it('业务管理员只看到业务部分', async () => {
    const html = await renderHtml(
      <AppUsageView
        data={{
          ...full,
          sections: ['activity', 'roles', 'approvals', 'data'],
          assistant: undefined,
          errors: undefined,
        }}
        app="crm"
      />,
    )
    expect(html).toContain('卡住的审批')
    expect(html).not.toContain('助理调用')
    expect(html).not.toContain('最近错误')
  })
  it('没有卡住的审批与错误时给出安心的说明', async () => {
    const html = await renderHtml(
      <AppUsageView
        data={{ ...full, approvals: { open: 0, overdue: 0, oldest: [] }, errors: { count7: 0, items: [] } }}
        app="crm"
      />,
    )
    expect(html).toContain('没有待处理的审批')
    expect(html).toContain('近 7 天没有出错')
  })
})
