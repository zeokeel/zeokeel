import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { I18nextProvider } from '@zeokeel/i18n'
import { renderToString } from 'react-dom/server'
import {
  createStaticHandler,
  createStaticRouter,
  Outlet,
  type RouteObject,
  type StaticHandlerContext,
  StaticRouterProvider,
} from 'react-router'
import { describe, expect, it } from 'vitest'
import { routeTable } from '../routes.tsx'
import { createConsoleI18n } from '../shared/i18n.ts'
import { RouteErrorPage, withRouteErrors } from './RouteError.tsx'

async function renderAt(routes: RouteObject[], path: string): Promise<string> {
  const handler = createStaticHandler(routes)
  const ctx = (await handler.query(new Request(`http://localhost${path}`))) as StaticHandlerContext
  const router = createStaticRouter(handler.dataRoutes, ctx)
  const i18n = await createConsoleI18n('zh-CN')
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <StaticRouterProvider router={router} context={ctx} hydrate={false} />
      </QueryClientProvider>
    </I18nextProvider>,
  )
}

/** 收集路由树中没有错误边界的路由 ID。 */
function missing(routes: readonly RouteObject[]): string[] {
  return routes.flatMap((r) => [
    ...(r.ErrorBoundary || r.errorElement ? [] : [r.id ?? r.path ?? '?']),
    ...missing(r.children ?? []),
  ])
}

describe('路由级错误边界（第 12.10.6 节、ADR-260）', () => {
  it('路由表中每一层路由都有错误边界（外壳内出错时外壳保留）', () => {
    expect(missing(routeTable)).toEqual([])
  })

  it('withRouteErrors 不覆盖已有的错误边界', () => {
    const out = withRouteErrors([{ id: 'a', ErrorBoundary: Own, children: [{ id: 'b' }] }])
    expect(out[0]?.ErrorBoundary).toBe(Own)
    expect(out[0]?.children?.[0]?.ErrorBoundary).toBe(RouteErrorPage)
  })

  it('页面出错时显示业务化错误页：诊断编号、重试、返回、复制；外壳仍在', async () => {
    const routes = withRouteErrors([
      {
        id: 'shell',
        path: '/',
        Component: ShellProbe,
        children: [
          {
            id: 'page',
            path: 'x',
            loader: () => {
              throw new TypeError('items.map is not a function')
            },
            Component: () => null,
          },
        ],
      },
    ])
    const html = await renderAt(routes, '/x')
    expect(html).toContain('data-zk="shell-chrome"')
    expect(html).toContain('页面出了点问题')
    expect(html).toMatch(/诊断编号 ZK-[0-9A-Z]+-[0-9A-Z]{4}/)
    expect(html).toContain('data-action="crash-retry"')
    expect(html).toContain('data-action="crash-back"')
    expect(html).toContain('data-action="crash-copy"')
    expect(html).not.toContain('Unexpected Application Error')
    expect(html).not.toContain('items.map')
  })
})

function ShellProbe() {
  return (
    <div data-zk="shell-chrome">
      外壳 <Outlet />
    </div>
  )
}
function Own() {
  return null
}
