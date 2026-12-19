import {
  ApartmentOutlined,
  ApiOutlined,
  AppstoreOutlined,
  AuditOutlined,
  BankOutlined,
  BarChartOutlined,
  CalendarOutlined,
  ChromeOutlined,
  CloudServerOutlined,
  ClusterOutlined,
  CodeOutlined,
  CommentOutlined,
  CrownOutlined,
  DashboardOutlined,
  DesktopOutlined,
  DiffOutlined,
  FieldTimeOutlined,
  HistoryOutlined,
  IdcardOutlined,
  KeyOutlined,
  LinkOutlined,
  LoginOutlined,
  NotificationOutlined,
  PlayCircleOutlined,
  RestOutlined,
  RightOutlined,
  RobotOutlined,
  SafetyOutlined,
  ScheduleOutlined,
  SettingOutlined,
  SwapOutlined,
  TeamOutlined,
  ThunderboltOutlined,
  UserOutlined,
} from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, EmptyState, PageHeader, px, tokens } from '@zeokeel/ui'
import type { ReactNode } from 'react'
import { Link, useParams } from 'react-router'
import { adminSections } from '../shell/consoleNav.ts'
import { meNavIcon } from '../shell/navIcons.tsx'
import { navHref } from './nav.ts'
import type { NavGroup, NavItem } from './types.ts'
import { useNav } from './useNav.ts'

type SectionKey = 'build' | 'data' | 'access'

/** 应用管理（工作室 "高级"）各入口的图标与分组；说明文案为 appAdminEntry.desc.<key>。 */
const APP_ADMIN_ENTRY: Readonly<Record<string, { icon: ReactNode; section: SectionKey }>> = {
  dsl: { icon: <CodeOutlined />, section: 'build' },
  migrations: { icon: <HistoryOutlined />, section: 'build' },
  drift: { icon: <DiffOutlined />, section: 'build' },
  trash: { icon: <RestOutlined />, section: 'data' },
  runs: { icon: <PlayCircleOutlined />, section: 'data' },
  roles: { icon: <TeamOutlined />, section: 'access' },
  settings: { icon: <SettingOutlined />, section: 'access' },
  secrets: { icon: <KeyOutlined />, section: 'access' },
  inbound: { icon: <ApiOutlined />, section: 'access' },
  bi: { icon: <BarChartOutlined />, section: 'access' },
}
const SECTIONS: readonly SectionKey[] = ['build', 'data', 'access']

export interface NavIndexSection {
  key: string
  /** 分组标题的 i18n 键；不分组时省略。 */
  title?: string
  items: NavItem[]
}

/** 入口页的分组：应用管理按用途分为 定义与版本 / 数据与运行 / 访问与集成，其他入口页不分组。 */
export function navIndexSections(group: NavGroup, items: readonly NavItem[]): NavIndexSection[] {
  // 平台管理：与侧栏同样的分组（consoleNav.ADMIN_SECTION_DEFS，ADR-421）
  if (group === 'platform-admin')
    return adminSections(items).map((s) => ({ key: s.key, title: `shell.section.${s.key}`, items: s.items }))
  if (group !== 'app-admin') return items.length > 0 ? [{ key: 'all', items: [...items] }] : []
  return SECTIONS.map((key) => ({
    key,
    title: `appAdminEntry.section.${key}`,
    items: items.filter((i) => (APP_ADMIN_ENTRY[i.key]?.section ?? 'access') === key),
  })).filter((s) => s.items.length > 0)
}

/** 平台管理各入口的图标（走查：原来全是齿轮，无法一眼区分）。 */
const PLATFORM_ADMIN_ICON: Readonly<Record<string, ReactNode>> = {
  apps: <AppstoreOutlined />,
  users: <UserOutlined />,
  departments: <ApartmentOutlined />,
  companies: <BankOutlined />,
  positions: <IdcardOutlined />,
  groups: <TeamOutlined />,
  handover: <SwapOutlined />,
  calendars: <CalendarOutlined />,
  'login-methods': <LoginOutlined />,
  'oauth-clients': <ApiOutlined />,
  mcp: <SafetyOutlined />,
  'connector-catalog': <LinkOutlined />,
  federation: <ClusterOutlined />,
  bots: <CommentOutlined />,
  routines: <FieldTimeOutlined />,
  roles: <CrownOutlined />,
  assistant: <RobotOutlined />,
  models: <CloudServerOutlined />,
  skills: <ThunderboltOutlined />,
  runtime: <DesktopOutlined />,
  browser: <ChromeOutlined />,
  audit: <AuditOutlined />,
  jobs: <ScheduleOutlined />,
  settings: <SettingOutlined />,
  announce: <NotificationOutlined />,
  system: <DashboardOutlined />,
}

const entryIcon = (i: NavItem): ReactNode =>
  (i.group === 'app-admin' ? APP_ADMIN_ENTRY[i.key]?.icon : undefined) ??
  (i.group === 'platform-admin' ? PLATFORM_ADMIN_ICON[i.key] : undefined) ??
  (i.group === 'me' ? meNavIcon(i.key) : <SettingOutlined />)

/** 入口说明的 i18n 键：应用管理与平台管理各自一套（同名入口如 roles、settings 含义不同）。 */
const descKey = (i: NavItem): string | undefined =>
  i.group === 'app-admin'
    ? `appAdminEntry.desc.${i.key}`
    : i.group === 'platform-admin'
      ? `adminEntry.desc.${i.key}`
      : undefined

/** 入口卡片：图标块 + 名称 + 一句说明，整卡可点。 */
function NavEntry({ item, href }: { item: NavItem; href: string }) {
  const { t } = useTranslation()
  const key = descKey(item)
  const desc = key ? t(key, { defaultValue: '' }) : ''
  return (
    <Link
      to={href}
      className="zk-card zk-card-interactive zk-card-link"
      data-zk="nav-entry"
      data-key={item.key}
      style={{ display: 'flex', alignItems: 'flex-start', gap: tokens.space[3], padding: tokens.space[4] }}
    >
      <span
        aria-hidden="true"
        style={{
          flex: 'none',
          width: 32,
          height: 32,
          display: 'inline-flex',
          alignItems: 'center',
          justifyContent: 'center',
          borderRadius: tokens.radius.control,
          background: cssVar('color.primaryBgSubtle'),
          color: cssVar('color.primary'),
          fontSize: tokens.font.size.md,
        }}
      >
        {entryIcon(item)}
      </span>
      <span style={{ minWidth: 0, flex: 1 }}>
        <span
          style={{
            display: 'block',
            fontWeight: tokens.font.weight.semibold,
            color: cssVar('color.text'),
            lineHeight: px(tokens.font.lineHeight.base),
          }}
        >
          {t(item.label)}
        </span>
        {desc && (
          <span
            style={{
              display: 'block',
              marginTop: tokens.space[1],
              fontSize: tokens.font.size.xs,
              lineHeight: px(tokens.font.lineHeight.xs),
              color: cssVar('color.textSecondary'),
            }}
          >
            {desc}
          </span>
        )}
      </span>
      <RightOutlined aria-hidden="true" style={{ color: cssVar('color.textTertiary'), marginTop: tokens.space[1] }} />
    </Link>
  )
}

/** 入口页视图：页头（卡片外）+ 分组的入口卡片。 */
export function NavIndexView({
  title,
  sections,
  hrefOf,
  intro,
}: {
  title: string
  sections: readonly NavIndexSection[]
  hrefOf: (i: NavItem) => string
  /** 页头与入口分组之间的内容（管理概览，ADR-487）。 */
  intro?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <>
      <PageHeader title={t(title)} />
      {intro}
      {sections.length === 0 ? (
        <EmptyState illustration="apps" title={t('states.nav.empty')} />
      ) : (
        sections.map((s) => (
          <section key={s.key} style={{ marginBottom: tokens.space[6] }} data-zk="nav-section">
            {s.title && (
              <h2
                style={{
                  margin: `0 0 ${px(tokens.space[3])}`,
                  fontSize: tokens.font.size.base,
                  fontWeight: tokens.font.weight.semibold,
                  color: cssVar('color.textSecondary'),
                }}
              >
                {t(s.title)}
              </h2>
            )}
            <div className="zk-grid">
              {s.items.map((i) => (
                <NavEntry key={i.key} item={i} href={hrefOf(i)} />
              ))}
            </div>
          </section>
        ))
      )}
    </>
  )
}

/** 入口页：列出某个导航分组中当前用户可见的项（/admin、/me、工作室 "高级"）。 */
export function NavIndex({ group, title, intro }: { group: NavGroup; title: string; intro?: ReactNode }) {
  const { app } = useParams()
  const items = useNav(group, app)
  return (
    <NavIndexView
      title={title}
      sections={navIndexSections(group, items)}
      hrefOf={(i) => navHref(i, app)}
      intro={intro}
    />
  )
}
