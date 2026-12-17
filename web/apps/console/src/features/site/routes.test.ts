import { matchRoutes, type RouteObject } from 'react-router'
import { describe, expect, it } from 'vitest'
import { routeTable } from '../../routes.tsx'
import { siteRouteTable } from './routes.tsx'

const ids = (path: string) => matchRoutes(routeTable, path)?.map((m) => m.route.id) ?? []
const page = (path: string) => ids(path).at(-1)

describe('应用站点路由（第 12.2 节 SiteShell）', () => {
  it.each([
    ['/a/crm', 'site:app-home'],
    ['/a/crm/views/pipeline', 'site:view'],
    ['/a/crm/objects/deal', 'site:object-list'],
    ['/a/crm/objects/deal/new', 'site:object-new'],
    ['/a/crm/objects/deal/0193', 'site:object-detail'],
    ['/a/crm/objects/deal/0193/edit', 'site:object-edit'],
    ['/a/crm/approvals', 'site:approvals'],
    ['/a/crm/search', 'site:app-search'],
    ['/a/crm/notifications', 'site-notifications'],
    ['/a/crm/me', 'site-me'],
    ['/t/crm', 'site-test:app-home'],
    ['/t/crm/objects/deal/0193/edit', 'site-test:object-edit'],
    ['/t/crm/approvals', 'site-test:approvals'],
    ['/t/crm/me', 'site-test:site-me'],
  ])('%s → %s', (path, id) => {
    expect(page(path)).toBe(id)
  })

  it('站点页面在 SiteShell 中，不在平台控制台框架中', () => {
    for (const path of ['/a/crm', '/a/crm/objects/deal', '/t/crm/approvals']) {
      const chain = ids(path)
      expect(chain).toContain(path.startsWith('/t/') ? 'site-test' : 'site')
      expect(chain).not.toContain('shell')
      expect(chain[0]).toBe('root')
    }
  })

  it('只收集声明 shell: site 的应用页面（应用管理、AI 助手不进入站点）', () => {
    const app: RouteObject[] = [
      { id: 'p', path: 'x', handle: { frame: 'app', shell: 'site' } },
      { id: 'admin', path: 'admin/*', handle: { frame: 'app' } },
    ]
    const [prod, test] = siteRouteTable(app)
    const childIds = (r: RouteObject | undefined) => (r?.children ?? []).map((c) => c.id)
    expect(prod?.path).toBe('/a/:app')
    expect(test?.path).toBe('/t/:app')
    expect(childIds(prod)).toContain('site:p')
    expect(childIds(prod)).not.toContain('site:admin')
    expect(childIds(test)).toContain('site-test:p')
    expect(ids('/a/crm/admin')).not.toContain('site')
    expect(ids('/a/crm/assistant')).not.toContain('site:app-assistant')
  })
})
