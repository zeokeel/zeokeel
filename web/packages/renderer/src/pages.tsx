// 应用页面：按页面/关注点拆分到 pages/*，本文件保留原有导出路径以兼容既有 import。
export { RendererProvider, useApiClient, useManifest } from './context.tsx'
export { AppNavigation } from './pages/AppNavigation.tsx'
export { type DetailContext, type DetailExtensionProps, ObjectDetailPage, RelatedSection } from './pages/detail.tsx'
export { ObjectFormPage } from './pages/form.tsx'
export { ObjectListPage } from './pages/list.tsx'
export { ViewPage } from './pages/views.tsx'
