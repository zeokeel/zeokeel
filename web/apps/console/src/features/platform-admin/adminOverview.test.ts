import type { AppItem, SystemStatusOutput } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { adminAttention, adminNumbers } from './adminOverview.ts'
import type { ReadinessOutput } from './readinessLogic.ts'

const readiness: ReadinessOutput = {
  ready: false,
  billingMode: 'metering',
  items: [
    { key: 'assistant_enabled', status: 'ok', blocking: false, facts: {} },
    { key: 'model', status: 'todo', blocking: true, facts: {} },
    { key: 'price', status: 'warn', blocking: false, facts: { missingModels: ['qwen'] } },
    { key: 'runtime', status: 'off', blocking: false, facts: {} },
  ],
}

const status = {
  checkedAt: 't',
  database: { serverVersion: '19', schemaVersion: 69 },
  instances: [],
  jobs: [],
  apps: { active: 2, disabled: 1 },
  assistant: { enabled: true, configured: true, tokensToday: 1234 },
  health: {
    assistant: { status: 'ok', running: 3 },
    billing: { status: 'ok', enforced: false },
    runtime: { status: 'ok', enabled: true },
    ops: {
      checks: [
        { id: 'disk_space', name: '磁盘空间', status: 'warning', message: '剩余 8%' },
        { id: 'queue_health', name: '队列', status: 'ok' },
      ],
      failedJobs: [{ id: 'j1', queue: 'q', kind: 'k' }],
    },
  },
} as SystemStatusOutput

const apps = [
  { key: 'crm', name: '客户', status: 'active', ownerCount: 1 },
  { key: 'oa', name: '办公', status: 'active', ownerCount: 0 },
  { key: 'hr', name: '人事', status: 'disabled', ownerCount: 0 },
  { key: 'x', name: '删除中', status: 'deleting', ownerCount: 0 },
] as AppItem[]

describe('管理概览（/admin，ADR-487）', () => {
  it('需要处理：阻塞项在前，其次需要注意；只列未就绪的项', () => {
    const items = adminAttention({ readiness, status, apps })
    expect(items.map((i) => i.key)).toEqual([
      'readiness.model',
      'readiness.price',
      'apps.ownerless',
      'check.disk_space',
      'jobs.failed',
    ])
    expect(items[0]).toMatchObject({ tone: 'error', href: '/admin/models' })
    expect(items[1]).toMatchObject({ tone: 'warning', models: 'qwen' })
    expect(items.find((i) => i.key === 'apps.ownerless')).toMatchObject({ count: 2, href: '/admin/apps?view=list' })
    expect(items.find((i) => i.key === 'check.disk_space')).toMatchObject({ title: '磁盘空间', text: '剩余 8%' })
    expect(items.find((i) => i.key === 'jobs.failed')).toMatchObject({ count: 1, href: '/admin/jobs' })
  })

  it('没有权限读取的数据（undefined）不产生待办；全部正常时为空', () => {
    expect(adminAttention({})).toEqual([])
    const okApps = apps.slice(0, 1)
    expect(adminAttention({ apps: okApps })).toEqual([])
  })

  it('关键数字：应用（已上线 / 全部）、今日 AI 用量、进行中的助理任务', () => {
    expect(adminNumbers({ status, apps })).toEqual({
      appsLive: 2,
      appsTotal: 3,
      tokensToday: 1234,
      running: 3,
    })
    expect(adminNumbers({})).toEqual({})
  })
})
