import { useTranslation } from '@zeokeel/i18n'
import { useState } from 'react'
import { matchPath, Outlet, useLocation } from 'react-router'
import { ShellFrame, useShellGuards } from '../../shell/ShellFrame.tsx'
import { SidebarNav } from '../../shell/Sidebar.tsx'
import { adminEntryHref, shellContext } from '../../shell/shellNav.ts'
import { useConsoleContext } from '../../shell/useConsole.ts'
import { useNav } from '../useNav.ts'
import { usePendingSummary } from './aiworkHooks.ts'
import { HistoryRail } from './HistoryRail.tsx'
import { TopbarSlotProvider } from './topbarSlot.tsx'
import './aiwork.css'

/** 地址中的会话 ID（布局路由读不到子路由参数，按地址匹配）。 */
export function conversationIdOf(pathname: string): string | undefined {
  return matchPath('/assistant/c/:conversationId', pathname)?.params.conversationId ?? undefined
}

/** 对话页（新对话、某段对话）全高不滚动；其余（文件、任务、管理后台……）按普通页面整页滚动。 */
export function isConversationPath(pathname: string): boolean {
  return /^\/assistant\/?$/.test(pathname) || conversationIdOf(pathname) !== undefined
}

/**
 * 统一外壳（第 12.11.1、21.3.3 节，ADR-424；取代原控制台外壳与 AI 工作台外壳两套布局）：
 * 全站一套左侧栏、没有顶部 header（shell/ShellFrame.tsx）。侧栏中部随位置切换：
 * - AI（默认）：新对话与搜索对话、两行小图标、"应用（N）"、按日期分组的对话列表、助理身份与设置（HistoryRail）；
 * - 管理后台（/admin/*）：顶部 "返回 AI" + 管理分组导航；个人设置（/me/*）、构建工作室（/studio/:app）同样带 "返回 AI"；
 * - 不能用个人助理的用户：我的应用、待办、模板库等主导航。
 * 对话页的内容区顶部有页面工具条（连接器小图标、"本对话"，ADR-425、426），经 TopbarSlot 放入。
 */
export function AiShellLayout() {
  useShellGuards()
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const ctx = useConsoleContext()
  const where = shellContext(pathname)
  const adminHref = adminEntryHref(useNav('platform-admin'))
  const [slot, setSlot] = useState<HTMLElement | null>(null)
  const activeId = conversationIdOf(pathname)
  const conversationPage = isConversationPath(pathname)
  // 身份就绪且不能用个人助理时才换成主导航，避免能用助理的人看到一闪而过的旧导航
  const aiRail = where.kind === 'ai' && !(ctx.ready && !ctx.hasAssistant)
  const pendingTotal = usePendingSummary()?.total ?? 0

  return (
    <ShellFrame
      zk="ai-shell"
      label={t('aiShell.rail.label')}
      nav={(close) =>
        aiRail ? (
          <HistoryRail activeId={activeId} onNavigate={close} />
        ) : (
          <SidebarNav context={where} canSeeTemplates={ctx.canBuild} canCreate={ctx.canCreate} apps={ctx.apps} />
        )
      }
      {...(conversationPage
        ? { bar: <div ref={setSlot} data-zk="ai-topbar-slot" className="zk-shell-pagebar-slot" /> }
        : {})}
      fullHeight={conversationPage}
      pending={aiRail ? pendingTotal : 0}
      pendingLabel={`${t('aiShell.rail.toggle')}（${t('aiShell.rail.pending', { count: pendingTotal })}）`}
      adminHref={adminHref}
    >
      <TopbarSlotProvider value={slot}>
        <Outlet />
      </TopbarSlotProvider>
    </ShellFrame>
  )
}
