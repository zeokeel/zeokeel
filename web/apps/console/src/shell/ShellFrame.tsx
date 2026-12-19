import { ArrowLeftOutlined, ControlOutlined } from '@ant-design/icons'
import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useMe } from '@zeokeel/renderer'
import { px, SkipLink, tokens, useMediaQuery } from '@zeokeel/ui'
import { Badge, Drawer } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { ShellBackdrop } from '../features/appearance/ShellBackdrop.tsx'
import { DeploymentTag } from '../shared/DeploymentTag.tsx'
import { GlobalSearch } from './GlobalSearch.tsx'
import { Logo } from './Logo.tsx'
import { redirectToMobileIfNeeded } from './mobileRedirect.ts'
import { NotificationBell } from './NotificationBell.tsx'
import { ExpandSidebarButton, SidebarBrand } from './ShellChrome.tsx'
import { AI_HOME, shellContext } from './shellNav.ts'
import { TaskCenter } from './TaskCenter.tsx'
import { UserMenu, type UserMenuProps } from './UserMenu.tsx'
import { useConsoleContext } from './useConsole.ts'
import './chrome.css'

/** 侧栏常驻的最小视口宽度；更窄时侧栏改为左侧抽屉（内容相同，ADR-424）。 */
export const SIDER_MIN = 900
const COLLAPSE_KEY = 'zeokeel.shell.siderCollapsed'
const SHELL_DRAWER_ID = 'shell-drawer'

function readCollapsed(): boolean {
  try {
    return localStorage.getItem(COLLAPSE_KEY) === '1'
  } catch {
    return false
  }
}

/** 外壳共用的守卫：未登录跳登录页；手机访问桌面地址时跳到手机版（B12，ADR-354）。 */
export function useShellGuards() {
  const me = useMe()
  const navigate = useNavigate()
  const location = useLocation()
  useEffect(() => {
    if (me.error instanceof ApiError && me.error.code === 'unauthenticated') {
      navigate(`/login?returnTo=${encodeURIComponent(location.pathname + location.search)}`, { replace: true })
    }
  }, [me.error, navigate, location])
  useEffect(() => {
    redirectToMobileIfNeeded(location)
  }, [location])
}

/** 管理后台、个人设置、构建工作室、业务应用侧栏顶部的 "返回 AI"。 */
export function BackToAi({ onClick }: { onClick?: () => void }) {
  const { t } = useTranslation()
  return (
    <Link to={AI_HOME} className="zk-nav-back zk-shell-back" data-action="back-to-ai" onClick={onClick}>
      <ArrowLeftOutlined />
      {t('chrome.shell.backToAi')}
    </Link>
  )
}

/**
 * 侧栏底部（ADR-424）：头像与个人菜单（个人设置、外观、退出；PWA 等功能经 UserMenu 的扩展点追加菜单项）、
 * 有管理权限时的 "管理后台"、任务中心（能用个人助理时）、通知铃，后三者为图标加角标。
 */
export function SidebarDock({ adminHref, user }: { adminHref?: string | undefined; user?: UserMenuProps }) {
  const { t } = useTranslation()
  const ctx = useConsoleContext()
  const inAdmin = shellContext(useLocation().pathname).kind === 'admin'
  return (
    <div className="zk-shell-dock" data-zk="sidebar-dock">
      <UserMenu placement="topLeft" {...user} />
      {adminHref && (
        <Link
          to={adminHref}
          className="zk-shell-dock-icon zk-shell-dock-labeled"
          data-action="admin-entry"
          {...(inAdmin ? { 'aria-current': 'page' as const } : {})}
          aria-label={t('chrome.shell.admin')}
          title={t('chrome.shell.admin')}
        >
          <ControlOutlined />
          <span className="zk-shell-dock-label">{t('chrome.shell.adminShort')}</span>
        </Link>
      )}
      {ctx.hasAssistant && <TaskCenter placement="topLeft" />}
      <NotificationBell placement="topLeft" />
    </div>
  )
}

export interface ShellFrameProps {
  /** 侧栏的无障碍名称。 */
  label: string
  /** 侧栏中部（品牌与搜索之下、底部之上）；close 在抽屉里点了导航后关闭抽屉。 */
  nav: (close: () => void) => ReactNode
  /** 页面工具条（内容区顶部，不是顶栏）：对话页的连接器与 "本对话"。侧栏收起或窄屏时也放展开按钮。 */
  bar?: ReactNode
  /** 内容区占满一屏、内部滚动（对话页）；否则整页滚动。 */
  fullHeight?: boolean
  /** 侧栏收起时 "展开侧栏" 上的角标（待处理数量）。 */
  pending?: number
  pendingLabel?: string
  adminHref?: string | undefined
  user?: UserMenuProps
  /** 外层 data-zk（AI 外壳为 ai-shell，业务应用为 site-shell）。 */
  zk?: string
  /** 内容区之上、整列宽的横条（测试版工具条等）。 */
  banner?: ReactNode
  /** 内容区之下（业务应用页脚）。 */
  footer?: ReactNode
  mainClassName?: string
  children?: ReactNode
}

/**
 * 统一外壳（第 12.11.1 节，ADR-424）：全站一套左侧栏，没有顶部 header。
 * 侧栏自上而下：品牌区（Logo、部署环境、收起）→ 全局搜索 → 中部（AI 侧栏 / 管理分组 / 个人设置 / 工作室 / 业务应用导航）
 * → 底部（头像与个人菜单、管理后台、任务、通知）。窄于 900 时侧栏改为左侧抽屉，内容相同；
 * 侧栏收起或在抽屉里时，内容区顶部的页面工具条放 "展开侧栏"（带待处理角标）与 Logo。
 */
export function ShellFrame({
  label,
  nav,
  bar,
  fullHeight = false,
  pending = 0,
  pendingLabel,
  adminHref,
  user,
  zk,
  banner,
  footer,
  mainClassName,
  children,
}: ShellFrameProps) {
  const { t } = useTranslation()
  const ctx = useConsoleContext()
  const wide = useMediaQuery(`(min-width: ${px(SIDER_MIN)})`)
  const [collapsed, setCollapsed] = useState(readCollapsed)
  const [drawer, setDrawer] = useState(false)
  const product = t('shell.product')
  const railShown = wide && !collapsed

  useEffect(() => {
    if (wide) setDrawer(false)
  }, [wide])

  const toggle = () => {
    if (!wide) {
      setDrawer(true)
      return
    }
    const v = !collapsed
    setCollapsed(v)
    try {
      localStorage.setItem(COLLAPSE_KEY, v ? '1' : '0')
    } catch {}
  }
  const close = () => setDrawer(false)
  const search = (
    <div className="zk-shell-search" data-zk="sidebar-search">
      <GlobalSearch apps={ctx.apps} withTemplates={ctx.canBuild} canAsk={ctx.hasAssistant} />
    </div>
  )
  const showBar = bar !== undefined || !railShown

  return (
    <div
      className="zk-shell"
      data-zk={zk}
      data-full={fullHeight ? 'true' : 'false'}
      data-sider={railShown ? 'shown' : 'hidden'}
    >
      <SkipLink />
      {/* 背景与玻璃（第 12.10.7 节，r8glass）：纯色背景时不渲染 */}
      <ShellBackdrop />
      {railShown && (
        <div className="zk-shell-rail" data-zk="sider-rail">
          <aside
            className="zk-shell-sider zk-sider"
            data-zk="app-sider"
            aria-label={label}
            style={{ width: tokens.layout.siderWidth }}
          >
            <SidebarBrand product={product} onToggle={toggle} toggleAction="sider-toggle" extra={<DeploymentTag />} />
            {search}
            <div className="zk-shell-nav">{nav(close)}</div>
            <SidebarDock adminHref={adminHref} {...(user ? { user } : {})} />
          </aside>
        </div>
      )}
      <div className="zk-shell-col">
        {banner}
        {showBar && (
          <div className="zk-shell-pagebar" data-zk="shell-pagebar">
            {!railShown && (
              <>
                <ExpandSidebarButton
                  onClick={toggle}
                  action={wide ? 'sider-toggle' : 'sider-drawer'}
                  {...(wide ? {} : { controls: SHELL_DRAWER_ID, expanded: drawer })}
                  {...(pending > 0 && pendingLabel ? { label: pendingLabel } : {})}
                  badge={(btn) => (
                    <Badge count={pending} size="small" offset={[-4, 4]} title={pendingLabel}>
                      {btn}
                    </Badge>
                  )}
                />
                <Logo name={product} compact={!wide} />
                <DeploymentTag />
              </>
            )}
            <div className="zk-shell-pagebar-slot">{bar}</div>
          </div>
        )}
        <main
          id="main"
          tabIndex={-1}
          data-zk="app-main"
          className={fullHeight ? 'zk-shell-main-full' : (mainClassName ?? 'zk-page')}
        >
          {children}
        </main>
        {footer}
      </div>
      <Drawer
        open={!wide && drawer}
        placement="left"
        title={<Logo name={product} />}
        onClose={close}
        size={tokens.layout.siderWidth + 20}
        rootClassName="zk-shell-drawer"
        styles={{ body: { padding: 0, display: 'flex', flexDirection: 'column' } }}
      >
        <div id={SHELL_DRAWER_ID} className="zk-shell-drawer-body">
          {search}
          <div className="zk-shell-nav" onClickCapture={(e) => (e.target as HTMLElement).closest('a') && close()}>
            {nav(close)}
          </div>
          <SidebarDock adminHref={adminHref} {...(user ? { user } : {})} />
        </div>
      </Drawer>
    </div>
  )
}
