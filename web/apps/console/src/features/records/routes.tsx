import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'

type Pages = typeof import('./AppPages.tsx')

// 应用页面按需加载（第 12.2 节）：渲染器的表格、表单、仪表盘（ECharts）只在打开应用时下载
const pages = (pick: (m: Pages) => RouteObject['Component'] & object) => lazyPage(() => import('./AppPages.tsx'), pick)

const app = (id: string, path: string | undefined, page: ReturnType<typeof lazyPage>): RouteObject =>
  path === undefined
    ? { id, index: true, ...page, handle: { frame: 'app', shell: 'site' } }
    : { id, path, ...page, handle: { frame: 'app', shell: 'site' } }

// 应用内页面（第 12.2 节）：应用和对象作为路由参数。
export const routes: RouteObject[] = [
  app(
    'app-home',
    undefined,
    pages((m) => m.AppHomePage),
  ),
  app(
    'view',
    'views/:view',
    pages((m) => m.ViewRoute),
  ),
  app(
    'object-list',
    'objects/:object',
    pages((m) => m.ObjectListRoute),
  ),
  app(
    'object-new',
    'objects/:object/new',
    pages((m) => m.ObjectNewRoute),
  ),
  app(
    'object-detail',
    'objects/:object/:id',
    pages((m) => m.ObjectDetailRoute),
  ),
  app(
    'object-edit',
    'objects/:object/:id/edit',
    pages((m) => m.ObjectEditRoute),
  ),
  app(
    'app-search',
    'search',
    lazyPage(
      () => import('./SearchPage.tsx'),
      (m) => m.SearchPage,
    ),
  ),
]

export const nav: NavItem[] = [
  {
    key: 'search',
    group: 'app',
    label: 'search.title',
    path: 'search',
    order: 20,
    requires: { capability: '{app}.search' },
  },
]
