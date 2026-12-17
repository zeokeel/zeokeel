import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'
import { HomePage } from './HomePage.tsx'

// 首页与我的应用（第 12.11.2 节）。第八轮取消工作台（ADR-440）：`/` 与旧地址 `/workbench` 只做跳转到 AI 首页，
// 跳转组件很小、直接在入口；其余页面按需加载（第 12.2 节）。
export const routes: RouteObject[] = [
  { id: 'workbench', index: true, Component: HomePage },
  { id: 'workbench-legacy', path: 'workbench', Component: HomePage },
  {
    id: 'my-apps',
    path: 'apps',
    ...lazyPage(
      () => import('./MyAppsPage.tsx'),
      (m) => m.MyAppsPage,
    ),
  },
  {
    id: 'todo-center',
    path: 'todo',
    ...lazyPage(
      () => import('./TodoCenterPage.tsx'),
      (m) => m.TodoCenterPage,
    ),
  },
]

// 待办中心在侧边栏主导航中（工作台之后，ADR-092）
export const nav: NavItem[] = [{ key: 'todo', group: 'main', label: 'todo.title', path: '/todo', order: 5 }]
