import { useQuery } from '@tanstack/react-query'
import type { NotificationCountOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { Badge, SafeArea, TabBar } from 'antd-mobile'
import { Outlet, useLocation, useNavigate } from 'react-router'
import { useHasAssistant } from '../assistant/hasAssistant.ts'
import { OfflineSync } from '../drafts/OfflineSync.tsx'
import { badgeText, NOTIFICATION_COUNT_KEY } from '../notifications/model.ts'
import { AppsIcon, BellIcon, ChatIcon, TodoIcon, UserIcon } from './icons.tsx'
import { TabLink } from './TabLink.tsx'

export const NOTIFICATION_KEY = 'platform.notification.list'

const tabs = [
  { key: '/assistant', icon: <ChatIcon />, label: 'mobile.tab.assistant' },
  { key: '/', icon: <AppsIcon />, label: 'mobile.tab.apps' },
  { key: '/todo', icon: <TodoIcon />, label: 'mobile.tab.todo' },
  { key: '/notifications', icon: <BellIcon />, label: 'mobile.tab.notifications' },
  { key: '/me', icon: <UserIcon />, label: 'mobile.tab.me' },
] as const

/** 可见的标签：个人助理可用时 "助理" 排第一（助理为主、应用入口弱化，ADR-224）；不可用时没有。 */
export function visibleTabs(hasAssistant: boolean) {
  return tabs.filter((x) => x.key !== '/assistant' || hasAssistant)
}

/** 一级页面的底部标签栏：助理（可用时，排第一）、应用、待办、通知、我的。 */
export function TabLayout() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { pathname } = useLocation()
  const client = useApiClient()
  // 未读数用 platform.notification.count（ADR-093），与通知页共用查询
  const unread = useQuery({
    queryKey: NOTIFICATION_COUNT_KEY,
    queryFn: ({ signal }) => client.call<NotificationCountOutput>('platform.notification.count', {}, { signal }),
    refetchInterval: 60_000,
  })
  const badge = badgeText(unread.data?.unread ?? 0)
  // 助理标签只给能用个人助理的人（ADR-208）
  const hasAssistant = useHasAssistant()
  const visible = visibleTabs(hasAssistant)
  return (
    <div className="m-tabs-layout">
      <div className="m-tabs-content">
        <Outlet />
        <OfflineSync />
      </div>
      <nav className="m-tabbar" aria-label={t('mobile.tabbarLabel')}>
        <TabBar activeKey={pathname} onChange={(k) => navigate(k)} safeArea={false}>
          {visible.map((x) => (
            <TabBar.Item
              key={x.key}
              title={<TabLink to={x.key}>{t(x.label)}</TabLink>}
              icon={
                x.key === '/notifications' && badge !== undefined ? <Badge content={badge}>{x.icon}</Badge> : x.icon
              }
            />
          ))}
        </TabBar>
        <SafeArea position="bottom" />
      </nav>
    </div>
  )
}
