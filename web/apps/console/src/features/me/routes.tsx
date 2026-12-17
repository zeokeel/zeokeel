import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import { NavIndex } from '../NavIndex.tsx'
import type { NavItem } from '../types.ts'

function MeIndex() {
  return <NavIndex group="me" title="app.me" />
}

export const routes: RouteObject[] = [
  {
    id: 'me-security',
    path: 'me/security',
    ...lazyPage(
      () => import('./SecurityPage.tsx'),
      (m) => m.SecurityPage,
    ),
  },
  {
    id: 'me-preferences',
    path: 'me/preferences',
    ...lazyPage(
      () => import('./PreferencesPage.tsx'),
      (m) => m.PreferencesPage,
    ),
  },
  {
    id: 'me-notification-settings',
    path: 'me/notification-settings',
    ...lazyPage(
      () => import('./NotificationSettingsPage.tsx'),
      (m) => m.NotificationSettingsPage,
    ),
  },
  {
    id: 'me-consents',
    path: 'me/consents',
    ...lazyPage(
      () => import('./ConsentsPage.tsx'),
      (m) => m.ConsentsPage,
    ),
  },
  {
    id: 'me-delegate',
    path: 'me/delegate',
    handle: { requires: { capability: 'platform.delegate.set' } },
    ...lazyPage(
      () => import('./DelegatePage.tsx'),
      (m) => m.DelegatePage,
    ),
  },
  {
    id: 'me-api-tokens',
    path: 'me/api-tokens',
    handle: { requires: { ability: 'me.tokens', capability: 'platform.token.create' } },
    ...lazyPage(
      () => import('./ApiTokensPage.tsx'),
      (m) => m.ApiTokensPage,
    ),
  },
  {
    id: 'me-mcp',
    path: 'me/mcp',
    handle: { requires: { ability: 'me.mcp' } },
    ...lazyPage(
      () => import('./McpConnectPage.tsx'),
      (m) => m.McpConnectPage,
    ),
  },
  {
    id: 'me-browser',
    path: 'me/browser',
    handle: { requires: { ability: 'me.browser' } },
    ...lazyPage(
      () => import('./BrowserPage.tsx'),
      (m) => m.BrowserPage,
    ),
  },
  {
    id: 'me-skills',
    path: 'me/skills',
    handle: { requires: { ability: 'me.skills' } },
    ...lazyPage(
      () => import('./MySkillsPage.tsx'),
      (m) => m.MySkillsPage,
    ),
  },
  {
    id: 'me-assistant-rules',
    path: 'me/assistant-rules',
    handle: { requires: { capability: 'platform.assistant.personal.chat' } },
    ...lazyPage(
      () => import('./AssistantRulesPage.tsx'),
      (m) => m.AssistantRulesPage,
    ),
  },
  {
    id: 'me-usage',
    path: 'me/usage',
    handle: { requires: { ability: 'me.usage' } },
    ...lazyPage(
      () => import('./UsagePage.tsx'),
      (m) => m.UsagePage,
    ),
  },
  {
    id: 'me',
    path: 'me/*',
    ...lazyPage(
      async () => MeIndex,
      (c) => c,
    ),
  },
]

export const nav: NavItem[] = [
  { key: 'security', group: 'me', label: 'me.security', path: '/me/security', order: 10 },
  { key: 'preferences', group: 'me', label: 'me.preferences', path: '/me/preferences', order: 20 },
  {
    key: 'notification-settings',
    group: 'me',
    label: 'notifySettings.title',
    path: '/me/notification-settings',
    order: 25,
  },
  { key: 'consents', group: 'me', label: 'me.consents', path: '/me/consents', order: 30 },
  { key: 'mcp', group: 'me', label: 'mcpConnect.nav', path: '/me/mcp', order: 35, requires: { ability: 'me.mcp' } },
  {
    key: 'delegate',
    group: 'me',
    label: 'me.delegate',
    path: '/me/delegate',
    order: 32,
    requires: { capability: 'platform.delegate.set' },
  },
  {
    key: 'browser',
    group: 'me',
    label: 'meBrowser.nav',
    path: '/me/browser',
    order: 36,
    requires: { ability: 'me.browser' },
  },
  {
    key: 'skills',
    group: 'me',
    label: 'meSkills.nav',
    path: '/me/skills',
    order: 37,
    requires: { ability: 'me.skills' },
  },
  {
    key: 'assistant-rules',
    group: 'me',
    label: 'meAutoRules.nav',
    path: '/me/assistant-rules',
    order: 37.5,
    requires: { capability: 'platform.assistant.personal.chat' },
  },
  { key: 'usage', group: 'me', label: 'meUsage.nav', path: '/me/usage', order: 38, requires: { ability: 'me.usage' } },
  {
    key: 'api-tokens',
    group: 'me',
    label: 'me.apiTokens',
    path: '/me/api-tokens',
    order: 40,
    requires: { ability: 'me.tokens', capability: 'platform.token.create' },
  },
]
