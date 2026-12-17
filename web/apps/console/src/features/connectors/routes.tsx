import { Navigate, type RouteObject, useLocation } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'
import { legacyMcpTarget } from './paths.ts'

// 连接器（第 23.5.7.1 节，ADR-386）：员工 /me/connectors；管理后台 "连接器与机器人" 分组的连接器目录
// （企业机器人由 bots 功能以导航键 bots 加入同一分组；企业应用移到 "企业应用与登录"，见 platform-admin/routes.tsx，ADR-421）。

// 连接器、自定义连接、微信助理任一能力即可进入（微信卡片在这页上）
const MINE = ['platform.connector.mine', 'platform.federation.mine.list', 'platform.assistant.wechat.get']

/** 旧的「我的 MCP 连接」地址并入连接器页的自定义连接组。 */
function LegacyMcpRedirect() {
  const { search } = useLocation()
  return <Navigate to={legacyMcpTarget(search)} replace />
}

export const routes: RouteObject[] = [
  {
    id: 'me-connectors',
    path: 'me/connectors',
    handle: { requires: { capability: MINE } },
    ...lazyPage(
      () => import('./ConnectorsPage.tsx'),
      (m) => m.ConnectorsPage,
    ),
  },
  // 旧地址 "我的 MCP 连接"：并入连接器页的 "自定义连接"
  {
    id: 'me-mcp-connections',
    path: 'me/mcp-connections',
    // 只是跳转；与功能页一样按需注册（首屏不带功能路由）
    ...lazyPage(
      async () => LegacyMcpRedirect,
      (c) => c,
    ),
  },
  {
    id: 'admin-connector-catalog',
    path: 'admin/integrations/connectors',
    handle: { requires: { capability: 'platform.connector.catalog' } },
    ...lazyPage(
      () => import('./ConnectorCatalogPage.tsx'),
      (m) => m.ConnectorCatalogPage,
    ),
  },
]

export const nav: NavItem[] = [
  {
    key: 'connectors',
    group: 'me',
    label: 'connectors.title',
    path: '/me/connectors',
    order: 34,
    requires: { capability: MINE },
  },
  {
    key: 'connector-catalog',
    group: 'platform-admin',
    label: 'integrations.catalog',
    path: '/admin/integrations/connectors',
    order: 47,
    requires: { capability: 'platform.connector.catalog' },
  },
]
