import {
  BlockOutlined,
  BranchesOutlined,
  CheckSquareOutlined,
  ClusterOutlined,
  CodeOutlined,
  ControlOutlined,
  DatabaseOutlined,
  ExperimentOutlined,
  HistoryOutlined,
  HomeOutlined,
  LayoutOutlined,
  PlusOutlined,
  RocketOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons'
import type { AppItemV2 } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { usePermissionSet } from '@zeokeel/renderer'
import { AppIcon, cssVar, px, tokens } from '@zeokeel/ui'
import { Menu, type MenuProps } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import { Link, useLocation } from 'react-router'
import { navHref, selectedNavKey } from '../features/nav.ts'
import { useNav } from '../features/useNav.ts'
import { appAccessOf } from '../shared/workbenchLogic.ts'
import { adminNavSections, adminSectionLabel } from './consoleNav.ts'
import { ADMIN_HOME_ICON, ADMIN_SECTION_ICON, adminNavIcon, MY_APPS_ICON, meNavIcon } from './navIcons.tsx'
import { BackToAi } from './ShellFrame.tsx'
import type { ShellContext } from './shellNav.ts'
import { type StudioNavItem, type StudioNavKey, studioNavFor, studioNavGroups, studioSelected } from './studioNav.ts'

type Items = NonNullable<MenuProps['items']>

const STUDIO_ICON: Record<StudioNavKey, ReactNode> = {
  overview: <HomeOutlined />,
  build: <ThunderboltOutlined />,
  model: <DatabaseOutlined />,
  flows: <BranchesOutlined />,
  pages: <LayoutOutlined />,
  roles: <SafetyCertificateOutlined />,
  test: <ExperimentOutlined />,
  publish: <RocketOutlined />,
  settings: <ControlOutlined />,
  advanced: <CodeOutlined />,
  runs: <HistoryOutlined />,
}

/** 导航项：选中键即路径（菜单 onClick 不需要，链接本身可在新标签页打开）。 */
const link = (to: string, label: ReactNode, icon?: ReactNode) => ({
  key: to,
  icon,
  label: <Link to={to}>{label}</Link>,
})

/** 不能用个人助理时（AI 侧栏不可用）的主导航：我的应用、待办、模板库与其他主导航项（没有 "工作台"，ADR-424）。 */
function MainMenu({ canSeeTemplates, canCreate }: { canSeeTemplates: boolean; canCreate: boolean }) {
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const main = useNav('main').filter((i) => i.key !== 'home' && i.key !== 'notifications' && i.key !== 'assistant')
  const todo = main.filter((i) => i.key === 'todo')
  const items: Items = [
    link('/apps', t('shell.myApps'), MY_APPS_ICON),
    ...todo.map((i) => link(navHref(i), t(i.label), <CheckSquareOutlined />)),
    ...(canSeeTemplates ? [link('/templates', t('shell.templates'), <BlockOutlined />)] : []),
    ...(canCreate ? [link('/new', t('shell.newApp'), <PlusOutlined />)] : []),
    ...main.filter((i) => i.key !== 'todo').map((i) => link(navHref(i), t(i.label), <ClusterOutlined />)),
  ]
  const leaves = [
    { key: '/apps', group: 'main' as const, label: '', path: '/apps' },
    { key: '/templates', group: 'main' as const, label: '', path: '/templates' },
    ...main.map((i) => ({ ...i, key: navHref(i) })),
  ]
  const selected = selectedNavKey(leaves, pathname)
  return <Menu mode="inline" selectedKeys={selected ? [selected] : []} items={items} />
}

/** 管理后台的分组导航（分组定义见 consoleNav.ADMIN_SECTION_DEFS，ADR-421、424）。 */
function AdminMenu() {
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const admin = useNav('platform-admin')
  // 分组定义只在 consoleNav.ADMIN_SECTION_DEFS 一处（r8admin，ADR-421）；这里只按它渲染
  const sections = adminNavSections(admin).map((s) => ({ ...s, key: s.section }))
  // 平铺（ADR-490）：顶部 "概览" 与只有一项的分组（直接显示该项）；多项的分组是不可折叠的标题，入口全部直接可见
  const singles = sections.filter((s) => s.items.length === 1)
  const groups = sections.filter((s) => s.items.length > 1)
  const items: Items = [
    link('/admin', t('chrome.shell.adminHome'), ADMIN_HOME_ICON),
    ...singles.flatMap((s) =>
      s.items[0] ? [link(navHref(s.items[0]), t(adminSectionLabel(s)), ADMIN_SECTION_ICON[s.key])] : [],
    ),
    ...groups.map((s) => ({
      type: 'group' as const,
      key: `section:${s.key}`,
      label: t(s.label),
      children: s.items.map((i) => link(navHref(i), t(i.label), adminNavIcon(i.key))),
    })),
  ]
  const selected =
    pathname === '/admin' || pathname === '/admin/'
      ? '/admin'
      : selectedNavKey(
          admin.map((i) => ({ ...i, key: navHref(i) })),
          pathname,
        )
  return (
    <div data-zk="admin-nav">
      <div className="zk-shell-nav-title">{t('chrome.shell.admin')}</div>
      <Menu mode="inline" selectedKeys={selected ? [selected] : []} items={items} />
    </div>
  )
}

function MeMenu() {
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const me = useNav('me')
  const extra = useNav('main').filter((i) => i.key === 'notifications')
  const all = [...extra, ...me]
  const selected = selectedNavKey(
    all.map((i) => ({ ...i, key: navHref(i) })),
    pathname,
  )
  return (
    <Menu
      mode="inline"
      selectedKeys={selected ? [selected] : []}
      items={[
        {
          type: 'group',
          key: 'me',
          label: t('shell.personal'),
          children: all.map((i) => link(navHref(i), t(i.label), meNavIcon(i.key))),
        },
      ]}
    />
  )
}

function StudioMenu({ app, info }: { app: string; info?: AppItemV2 }) {
  const collapsed = false
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const base = `/studio/${encodeURIComponent(app)}`
  const name = info?.name ?? app
  const perms = usePermissionSet()
  // 按本人在该应用的权限过滤：业务管理员只见 "角色与成员"、"运行记录"，标题 "应用设置"（ADR-229、232）
  const studio = studioNavFor(perms === undefined ? undefined : appAccessOf(info ?? { key: app }, perms))
  const selected = studioSelected(pathname, studio.items)
  const groups = studioNavGroups(studio.items)
  const manualActive = groups.manual.some((n) => n.key === selected)
  const [manualOpen, setManualOpen] = useState(manualActive)
  // 直接进入 / 手动编辑页时自动展开；用户主动收起后不在同一页强行打开
  useEffect(() => {
    if (manualActive) setManualOpen(true)
  }, [manualActive])
  const item = (n: StudioNavItem) => ({
    key: n.key,
    icon: STUDIO_ICON[n.key],
    label: <Link to={n.path ? `${base}/${n.path}` : base}>{t(n.label)}</Link>,
  })
  const menuItems: Items =
    groups.primary.length === 0 || groups.manual.length === 0
      ? studio.items.map(item)
      : [
          ...groups.primary.map(item),
          {
            key: '__manual',
            icon: <CodeOutlined />,
            label: <span title={t('studioNav.manualHint')}>{t('studioNav.manual')}</span>,
            children: groups.manual.map(item),
          },
        ]
  return (
    <>
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: tokens.space[2] + 2,
          padding: collapsed ? `${px(tokens.space[2])} 0` : `${px(tokens.space[2])} ${px(tokens.space[5])}`,
          justifyContent: collapsed ? 'center' : undefined,
          marginBottom: tokens.space[1],
        }}
        title={name}
      >
        <AppIcon
          name={name}
          icon={info?.branding?.icon}
          logo={info?.branding?.logo}
          color={info?.branding?.primaryColor}
          size={28}
        />
        {!collapsed && (
          <div style={{ minWidth: 0 }}>
            <div
              style={{
                fontWeight: tokens.font.weight.semibold,
                color: cssVar('color.text'),
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {name}
            </div>
            <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>{t(studio.title)}</div>
          </div>
        )}
      </div>
      <Menu
        mode="inline"
        selectedKeys={[selected]}
        items={menuItems}
        {...(groups.primary.length > 0 && groups.manual.length > 0
          ? {
              openKeys: manualOpen ? ['__manual'] : [],
              onOpenChange: (keys: string[]) => setManualOpen(keys.includes('__manual')),
            }
          : {})}
      />
    </>
  )
}

export interface SidebarProps {
  context: ShellContext
  canSeeTemplates: boolean
  /** 能新建应用（权限集 app.create）：AI 侧栏不可用时主导航里有 "新建应用"。 */
  canCreate?: boolean
  apps: readonly AppItemV2[]
}

/**
 * 统一外壳侧栏的二级导航（第 12.11.1 节，ADR-424）：管理后台分组、个人设置、构建工作室，顶部都有 "返回 AI"；
 * AI 位置（ai）只在不能用个人助理时用到，列出我的应用、待办、模板库。
 */
export function SidebarNav({ context, canSeeTemplates, canCreate = false, apps }: SidebarProps) {
  const { t } = useTranslation()
  return (
    <nav aria-label={t('chrome.shell.nav')} style={{ paddingBlock: tokens.space[2] }}>
      {context.kind !== 'ai' && <BackToAi />}
      {context.kind === 'ai' && <MainMenu canSeeTemplates={canSeeTemplates} canCreate={canCreate} />}
      {context.kind === 'admin' && <AdminMenu />}
      {context.kind === 'me' && <MeMenu />}
      {context.kind === 'studio' && <StudioMenu app={context.app} info={apps.find((a) => a.key === context.app)} />}
    </nav>
  )
}
