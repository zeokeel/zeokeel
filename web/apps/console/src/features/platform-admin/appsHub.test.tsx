import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AppItemV2, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AppsGrid, appsView, filterApps, hubFilters, manageActions } from './AppsHub.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const render = (node: ReactNode) =>
  renderHtml(
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>,
  )

const access = { prod: true, test: true, admin: true }
const live = { key: 'crm', name: '客户', status: 'active', launchedAt: 't', hasDraft: false, myAccess: access }
const off = { key: 'oa', name: '办公', status: 'disabled', myAccess: access }

describe('统一的应用页（/apps 与 /admin/apps 同一页面，ADR-486）', () => {
  it('视图取 URL ?view=，否则取路由默认', () => {
    expect(appsView('', 'cards')).toBe('cards')
    expect(appsView('?view=list', 'cards')).toBe('list')
    expect(appsView('?view=cards', 'list')).toBe('cards')
    expect(appsView('?view=bogus', 'list')).toBe('list')
  })

  it('管理员多一个 "已停用" 筛选；普通构建者没有', () => {
    expect(hubFilters(true)).toEqual(['all', 'building', 'pending', 'live', 'disabled'])
    expect(hubFilters(false)).toEqual(['all', 'building', 'pending', 'live'])
  })

  it('按阶段筛选，含已停用', () => {
    const apps = [live, off] as AppItemV2[]
    expect(filterApps(apps, 'disabled', '').map((a) => a.key)).toEqual(['oa'])
    expect(filterApps(apps, 'live', '').map((a) => a.key)).toEqual(['crm'])
    expect(filterApps(apps, 'all', '办公').map((a) => a.key)).toEqual(['oa'])
  })

  it('卡片 "⋯" 里的管理操作：启停、导出、删除，可接管时加接管', () => {
    expect(manageActions('active', false)).toEqual(['disable', 'export', 'delete'])
    expect(manageActions('disabled', true)).toEqual(['enable', 'export', 'delete', 'takeover'])
    expect(manageActions('provisioning', true)).toEqual([])
  })

  it('管理员的卡片带 "⋯" 管理菜单，普通用户的没有', async () => {
    const apps = [live] as AppItemV2[]
    const admin = await render(<AppsGrid apps={apps} manage={{ canTakeover: false, onAction: () => {} }} />)
    expect(admin).toContain('data-action="row-more"')
    const user = await render(<AppsGrid apps={apps} />)
    expect(user).not.toContain('data-action="row-more"')
  })
})
