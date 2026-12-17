import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, normalizePermissions } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import type { RouteObject } from 'react-router'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../shared/testing.tsx'
import { guardRoute, RouteGuard } from './RouteGuard.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function wrap(node: React.ReactNode, perms?: ReturnType<typeof normalizePermissions>, caps?: Set<string>) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  if (perms) qc.setQueryData(PERMISSIONS_QUERY_KEY, perms)
  if (caps) qc.setQueryData(['capabilities', ''], caps)
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}

function Secret(): React.ReactElement {
  return <div>管理页内容</div>
}

describe('RouteGuard（第 12.11.5 节，ADR-232）', () => {
  it('不满足时显示业务化 "无权访问"：说明这里是什么、联系谁，不挂载页面', async () => {
    const html = await renderHtml(
      wrap(
        <RouteGuard requires={{ ability: 'admin.users' }} about="accessDenied.about.users">
          <Secret />
        </RouteGuard>,
        normalizePermissions({ abilities: ['me.mcp'] }),
      ),
    )
    expect(html).toContain('data-zk="access-denied"')
    expect(html).toContain('你没有权限访问这个页面')
    expect(html).toContain('这里是平台管理员管理用户与组织的地方')
    expect(html).toContain('需要权限？请联系平台管理员')
    expect(html).toContain('回到首页')
    expect(html).not.toContain('管理页内容')
  })

  it('应用内页面的说明为 "请联系该应用的负责人"', async () => {
    const html = await renderHtml(
      wrap(
        <RouteGuard requires={{ appAbility: 'develop' }}>
          <Secret />
        </RouteGuard>,
        normalizePermissions({ apps: [{ key: 'crm', use: true }] }),
      ),
      'zh-CN',
      '/studio/crm',
    )
    expect(html).toContain('需要权限？请联系该应用的负责人')
    expect(html).not.toContain('管理页内容')
  })

  it('权限集加载中显示骨架，不挂载页面', async () => {
    const html = await renderHtml(
      wrap(
        <RouteGuard requires={{ ability: 'admin.users' }}>
          <Secret />
        </RouteGuard>,
      ),
    )
    expect(html).toContain('data-zk="access-pending"')
    expect(html).not.toContain('管理页内容')
    expect(html).not.toContain('access-denied')
  })

  it('满足时渲染页面', async () => {
    const html = await renderHtml(
      wrap(
        <RouteGuard requires={{ ability: 'admin.users', capability: 'platform.user.list' }}>
          <Secret />
        </RouteGuard>,
        normalizePermissions({ abilities: ['admin.users'] }),
        new Set(['platform.user.list']),
      ),
    )
    expect(html).toContain('管理页内容')
  })
})

describe('guardRoute：路由表声明 handle.requires 的页面经守卫挂载', () => {
  it('lazy 路由：加载后的组件被守卫包住；没有 requires 的路由原样返回', async () => {
    const plain: RouteObject = { id: 'a', path: 'a', Component: Secret }
    expect(guardRoute(plain)).toBe(plain)
    const lazy: RouteObject = {
      id: 'b',
      path: 'b',
      handle: { requires: { ability: 'admin.users' } },
      lazy: async () => ({ Component: Secret }),
    }
    const g = guardRoute(lazy)
    expect(g).not.toBe(lazy)
    const loaded = await (g.lazy as () => Promise<{ Component: React.ComponentType }>)()
    expect(loaded.Component).not.toBe(Secret)
    const html = await renderHtml(wrap(<loaded.Component />, normalizePermissions({})))
    expect(html).toContain('access-denied')
    expect(html).not.toContain('管理页内容')
  })

  it('Component 路由与子路由同样处理', () => {
    const r: RouteObject = {
      id: 'c',
      path: 'c',
      handle: { requires: { ability: 'build' } },
      Component: Secret,
      children: [{ id: 'd', path: 'd', handle: { requires: { ability: 'build' } }, Component: Secret }],
    }
    const g = guardRoute(r)
    expect(g.Component).not.toBe(Secret)
    expect(g.children?.[0]?.Component).not.toBe(Secret)
  })
})
