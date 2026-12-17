import { describe, expect, it } from 'vitest'
import { appStage } from './appStage.ts'

const access = { prod: true, test: true, admin: true }

describe('appStage：应用卡片状态（第 12.11.2 节）', () => {
  it('创建中 / 停用优先', () => {
    expect(appStage({ status: 'provisioning' })).toBe('provisioning')
    expect(appStage({ status: 'disabled', myAccess: access, launchedAt: '2026-01-01T00:00:00Z' })).toBe('disabled')
  })
  it('v2：从未发布为构建中', () => {
    expect(appStage({ status: 'active', myAccess: access })).toBe('building')
    expect(appStage({ status: 'active', myAccess: access, launchedAt: null })).toBe('building')
  })
  it('已上线且有草稿为待发布，否则已上线', () => {
    expect(appStage({ status: 'active', myAccess: access, launchedAt: '2026-01-01T00:00:00Z', hasDraft: true })).toBe(
      'pending',
    )
    expect(appStage({ status: 'active', myAccess: access, launchedAt: '2026-01-01T00:00:00Z' })).toBe('live')
  })
  it('v1 后端（没有 myAccess）一律视为已上线', () => {
    expect(appStage({ status: 'active' })).toBe('live')
  })
})
