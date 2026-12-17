import type { RouteObject } from 'react-router'
import { MobileAssistantPage, MobileChatPage } from './assistant/AssistantPages.tsx'
import { MobileFilePreviewPage } from './assistant/MobileFilePreview.tsx'
import { MobileFilesPage } from './assistant/MobileFilesPage.tsx'
import { MobileKbListPage, MobileKbPage } from './knowledge/KnowledgePages.tsx'
import { withRouteErrors } from './layout/RouteError.tsx'
import { MobileSiteProd, MobileSiteTest } from './layout/SiteLayout.tsx'
import { TabLayout } from './layout/TabLayout.tsx'
import { MobileAutoRulesPage } from './me/AutoRulesPage.tsx'
import { MobileConnectorsPage } from './me/ConnectorsPage.tsx'
import { MobileMcpPage } from './me/McpPage.tsx'
import { MobileMemoryPage } from './me/MemoryPage.tsx'
import { MobileDelegatePage, MobileNotificationSettingsPage, MobilePasswordPage } from './me/pages.tsx'
import { MobileSkillsPage } from './me/SkillsPage.tsx'
import { AppHomePage } from './pages/AppHomePage.tsx'
import { ApprovalDetailPage } from './pages/ApprovalDetailPage.tsx'
import { AppsPage } from './pages/AppsPage.tsx'
import { ConfirmPage } from './pages/ConfirmPage.tsx'
import { LoginPage } from './pages/LoginPage.tsx'
import { MePage } from './pages/MePage.tsx'
import { NotFoundPage } from './pages/NotFoundPage.tsx'
import { NotificationsPage } from './pages/NotificationsPage.tsx'
import { ObjectListRoute, ViewRoute } from './pages/ObjectListPage.tsx'
import { RecordDetailPage } from './pages/RecordDetailPage.tsx'
import { RecordFormPage } from './pages/RecordFormPage.tsx'
import { SearchPage } from './pages/SearchPage.tsx'
import { TodoPage } from './pages/TodoPage.tsx'

/** 应用站点页面（相对 /a/:app 与 /t/:app，子路径与桌面端站点相同，第 12.6 节）。 */
function sitePages(prefix: string): RouteObject[] {
  const r = (id: string, path: string | undefined, Component: RouteObject['Component']): RouteObject =>
    path === undefined ? { id: prefix + id, index: true, Component } : { id: prefix + id, path, Component }
  return [
    r('app-home', undefined, AppHomePage),
    r('view', 'views/:view', ViewRoute),
    r('object-list', 'objects/:object', ObjectListRoute),
    r('object-new', 'objects/:object/new', RecordFormPage),
    r('object-detail', 'objects/:object/:id', RecordDetailPage),
    r('object-edit', 'objects/:object/:id/edit', RecordFormPage),
    r('approval', 'approvals/:id', ApprovalDetailPage),
    r('site-todo', 'todo', TodoPage),
    r('site-me', 'me', MePage),
    r('site-search', 'search', SearchPage),
  ]
}

/**
 * 移动端路由表（basename /m）：应用站点 /a/:app、/t/:app 与桌面端同构（第 12.2 节），一级页面带底部标签栏。
 * 看板、仪表盘、DSL 编辑、平台管理不在移动端提供（第 12.6 节）。
 * 每一层路由都有错误边界（ADR-260）：渲染异常显示业务化错误页，不出现英文默认错误页。
 */
export const routeTable: RouteObject[] = withRouteErrors([
  { id: 'login', path: '/login', Component: LoginPage },
  { id: 'confirm', path: '/confirm/:id', Component: ConfirmPage },
  // 个人助理对话（ADR-208）：不带底部标签栏
  { id: 'assistant-new', path: '/assistant/new', Component: MobileChatPage },
  { id: 'assistant-chat', path: '/assistant/c/:conversationId', Component: MobileChatPage },
  { id: 'assistant-files', path: '/assistant/files', Component: MobileFilesPage },
  { id: 'assistant-file-view', path: '/assistant/files/view', Component: MobileFilePreviewPage },
  // 知识库（U14，ADR-370）：与桌面同一地址，助理回答里的页面链接在手机上直接打开
  { id: 'assistant-knowledge', path: '/assistant/knowledge', Component: MobileKbListPage },
  { id: 'assistant-knowledge-base', path: '/assistant/knowledge/:kbId', Component: MobileKbPage },
  // 个人设置子页（ADR-121）：不带底部标签栏，顶部返回
  { id: 'me-delegate', path: '/me/delegate', Component: MobileDelegatePage },
  { id: 'me-notification-settings', path: '/me/notification-settings', Component: MobileNotificationSettingsPage },
  { id: 'me-password', path: '/me/password', Component: MobilePasswordPage },
  { id: 'me-assistant-rules', path: '/me/assistant-rules', Component: MobileAutoRulesPage },
  { id: 'me-memory', path: '/me/memory', Component: MobileMemoryPage },
  { id: 'me-skills', path: '/me/skills', Component: MobileSkillsPage },
  { id: 'me-mcp', path: '/me/mcp', Component: MobileMcpPage },
  { id: 'me-connectors', path: '/me/connectors', Component: MobileConnectorsPage },
  {
    id: 'tabs',
    path: '/',
    Component: TabLayout,
    children: [
      { id: 'apps', index: true, Component: AppsPage },
      { id: 'assistant', path: 'assistant', Component: MobileAssistantPage },
      { id: 'todo', path: 'todo', Component: TodoPage },
      { id: 'notifications', path: 'notifications', Component: NotificationsPage },
      { id: 'me', path: 'me', Component: MePage },
    ],
  },
  { id: 'site', path: '/a/:app', Component: MobileSiteProd, children: sitePages('') },
  { id: 'site-test', path: '/t/:app', Component: MobileSiteTest, children: sitePages('test-') },
  { id: 'not-found', path: '*', Component: NotFoundPage },
])
