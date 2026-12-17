import { lazy, Suspense } from 'react'
import type { RouteObject } from 'react-router'
import { lazyPage, PageFallback, withPageMessages } from '../lazy.tsx'
import { STUDIO_DEVELOP, STUDIO_MANAGE } from '../nav.ts'
import type { NavItem } from '../types.ts'

// 新建向导（第 14.6、14.7 节）、模板库（第 12.11.4 节）与构建工作室（第 12.11.3 节）。
// 全部按需加载（第 12.2 节）：设计器（xyflow）、AI 助手（assistant-ui）、Monaco 不进入首屏。
const studioPages = (pick: (m: typeof import('./StudioPages.tsx')) => NonNullable<RouteObject['Component']>) =>
  lazyPage(() => import('./StudioPages.tsx'), pick)
const templates = (pick: (m: typeof import('./TemplatesPages.tsx')) => NonNullable<RouteObject['Component']>) =>
  lazyPage(() => import('./TemplatesPages.tsx'), pick)
const modeling = (focus: 'flows' | 'pages') =>
  lazyPage(
    () => import('../modeling/ModelingFocus.tsx'),
    (m) => (focus === 'flows' ? m.FlowsPage : m.PagesPage),
  )

// 全局构建入口（模板库、新建向导）只给权限集含 build 的用户（ADR-229）
const BUILD = { ability: 'build' } as const
const BUILD_HANDLE = { requires: BUILD, about: 'accessDenied.about.templates' }

export const routes: RouteObject[] = [
  {
    id: 'new-app',
    path: 'new',
    handle: { requires: BUILD, about: 'accessDenied.about.templates' },
    ...lazyPage(
      () => import('./WizardPage.tsx'),
      (m) => m.WizardPage,
    ),
  },
  { id: 'templates', path: 'templates', ...templates((m) => m.TemplatesPage), handle: BUILD_HANDLE },
  { id: 'template-detail', path: 'templates/:name', ...templates((m) => m.TemplateDetailPage), handle: BUILD_HANDLE },
  {
    id: 'studio-overview',
    index: true,
    ...studioPages((m) => m.OverviewPage),
    handle: { frame: 'studio', requires: STUDIO_DEVELOP },
  },
  {
    id: 'studio-build',
    path: 'build',
    ...studioPages((m) => m.BuildPage),
    handle: { frame: 'studio', requires: STUDIO_DEVELOP },
  },
  // /flows 与深链接 /flows/:name 是同一路由（可选段），切换流程时不重新挂载
  {
    id: 'studio-flows',
    path: 'flows/:name?',
    ...modeling('flows'),
    handle: { frame: 'studio', requires: STUDIO_DEVELOP },
  },
  { id: 'studio-pages', path: 'pages', ...modeling('pages'), handle: { frame: 'studio', requires: STUDIO_DEVELOP } },
  {
    id: 'studio-test',
    path: 'test',
    ...studioPages((m) => m.TestPage),
    handle: { frame: 'studio', requires: STUDIO_DEVELOP },
  },
  {
    id: 'studio-publish',
    path: 'publish',
    ...studioPages((m) => m.PublishPage),
    handle: { frame: 'studio', requires: STUDIO_DEVELOP },
  },
  // 自动化流程运行记录（ADR-124）：导航归入 "流程与审批"
  {
    id: 'studio-runs',
    path: 'runs',
    ...lazyPage(
      () => import('./FlowRunsPage.tsx'),
      (m) => m.FlowRunsPage,
    ),
    handle: { frame: 'studio', requires: STUDIO_MANAGE },
  },
  // 使用情况（ADR-291）：业务管理员也可进入（看业务部分），内容由 platform.app.usage 按身份裁剪
  {
    id: 'studio-usage',
    path: 'usage',
    ...lazyPage(
      () => import('./AppUsagePanel.tsx'),
      (m) => m.UsagePage,
    ),
    handle: { frame: 'studio', requires: STUDIO_MANAGE },
  },
  {
    id: 'studio-appearance',
    path: 'settings/appearance',
    ...lazyPage(
      () => import('./AppearancePage.tsx'),
      (m) => m.AppearancePage,
    ),
    handle: { frame: 'studio', requires: STUDIO_DEVELOP },
  },
]

export const nav: NavItem[] = [
  // "高级" 入口页（app-admin 分组）中的运行记录（ADR-124）
  {
    key: 'runs',
    group: 'app-admin',
    label: 'flowRuns.nav',
    path: 'runs',
    order: 45,
    requires: { capability: '{app}.flow.list' },
  },
]

// 构建工作室布局（顶部条、AI 助手入口）同样按需加载
const LazyStudioLayout = lazy(async () => ({
  default: (await withPageMessages(import('./StudioLayout.tsx'))).StudioLayout,
}))

function StudioLayoutBoundary() {
  return (
    <Suspense fallback={<PageFallback />}>
      <LazyStudioLayout />
    </Suspense>
  )
}

export const studioLayout = StudioLayoutBoundary
