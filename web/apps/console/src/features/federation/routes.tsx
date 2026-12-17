import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'

export const routes: RouteObject[] = [
  // 外部授权回调：redirect_uri = <server.public_url>/federation/callback（第 10.14.4 节），不带框架
  {
    id: 'federation-callback',
    path: '/federation/callback',
    ...lazyPage(
      () => import('./CallbackPage.tsx'),
      (m) => m.FederationCallbackPage,
    ),
    handle: { frame: 'none' },
  },
  // 自定义连接（个人 MCP）的登录授权回调：redirect_uri = <server.public_url>/federation/mcp-callback（ADR-378），不带框架
  {
    id: 'federation-mcp-callback',
    path: '/federation/mcp-callback',
    ...lazyPage(
      () => import('./McpCallbackPage.tsx'),
      (m) => m.McpCallbackPage,
    ),
    handle: { frame: 'none' },
  },
  {
    id: 'platform-admin-federation',
    path: 'admin/federation',
    handle: { requires: { capability: 'platform.federation.list' } },
    ...lazyPage(
      () => import('./FederationPage.tsx'),
      (m) => m.FederationPage,
    ),
  },
  {
    id: 'me-connections',
    path: 'me/connections',
    handle: { requires: { ability: 'me.connections', capability: 'platform.federation.connections' } },
    ...lazyPage(
      () => import('./ConnectionsPage.tsx'),
      (m) => m.ConnectionsPage,
    ),
  },
  // 我的 MCP 连接（/me/mcp-connections）已并入 /me/connectors 的 "自定义连接"（ADR-386，features/connectors/routes.tsx）
]

export const nav: NavItem[] = [
  {
    key: 'federation',
    group: 'platform-admin',
    label: 'federation.title',
    path: '/admin/federation',
    order: 52,
    requires: { capability: 'platform.federation.list' },
  },
  {
    key: 'connections',
    group: 'me',
    label: 'connections.title',
    path: '/me/connections',
    order: 35,
    requires: { ability: 'me.connections', capability: 'platform.federation.connections' },
  },
]
