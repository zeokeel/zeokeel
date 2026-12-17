import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { renderToString } from 'react-dom/server'
import {
  createStaticHandler,
  createStaticRouter,
  type RouteObject,
  type StaticHandlerContext,
  StaticRouterProvider,
} from 'react-router'
import { describe, expect, it } from 'vitest'
import { publicRouteTable } from '../public/routes.tsx'
import { routeTable } from '../routes.tsx'
import { withRouteErrors } from './RouteError.tsx'

function missing(routes: readonly RouteObject[]): string[] {
  return routes.flatMap((r) => [
    ...(r.ErrorBoundary || r.errorElement ? [] : [r.id ?? r.path ?? '?']),
    ...missing(r.children ?? []),
  ])
}

describe('移动端路由级错误边界（ADR-260）', () => {
  it('登录后路由表与公开页路由表的每一层都有错误边界', () => {
    expect(missing(routeTable)).toEqual([])
    expect(missing(publicRouteTable)).toEqual([])
  })

  it('页面出错时显示业务化错误页，不出现英文默认错误页', async () => {
    const routes = withRouteErrors([
      {
        id: 'p',
        path: '/',
        loader: () => {
          throw new Error('boom')
        },
        Component: () => null,
      },
    ])
    const handler = createStaticHandler(routes)
    const ctx = (await handler.query(new Request('http://localhost/'))) as StaticHandlerContext
    const i18n = await createI18n('zh-CN')
    const html = renderToString(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={new QueryClient()}>
          <StaticRouterProvider router={createStaticRouter(handler.dataRoutes, ctx)} context={ctx} hydrate={false} />
        </QueryClientProvider>
      </I18nextProvider>,
    )
    expect(html).toContain('data-zk="m-route-error"')
    expect(html).toContain('页面出了点问题')
    expect(html).toContain('data-action="crash-copy"')
    expect(html).not.toContain('Unexpected Application Error')
  })
})
