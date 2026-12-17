import {
  CheckCircleFilled,
  CloseCircleFilled,
  EllipsisOutlined,
  ExclamationCircleFilled,
  ExportOutlined,
  LoadingOutlined,
  MinusCircleOutlined,
  RocketOutlined,
} from '@ant-design/icons'
import type { AppItemV2, TestEnvInfo } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { usePermissionSet } from '@zeokeel/renderer'
import {
  AppIcon,
  appStage,
  cssVar,
  EmptyState,
  EnvBadge,
  hairline,
  StatusTag,
  type TokenPath,
  tokens,
  useMediaQuery,
} from '@zeokeel/ui'
import { Badge, Button, Dropdown, Tooltip } from 'antd'
import type { ReactNode } from 'react'
import { Link, Navigate, Outlet, useLocation, useParams } from 'react-router'
import { appAccessOf } from '../../shared/workbenchLogic.ts'
import { AssistantLauncher } from '../assistant/AssistantLauncher.tsx'
import { PageFallback } from '../lazy.tsx'
import { useAppInfo, useDraft, usePublished, useTestEnv } from './api.ts'
import { versionChanges } from './logic.ts'

/** 测试版同步状态（设计器各页右上角，第 12.11.3 节）。 */
export function SyncStatus({ testenv }: { testenv: TestEnvInfo | null | undefined }) {
  const { t } = useTranslation()
  if (testenv === undefined) return null
  const s = testenv?.status ?? 'none'
  const [icon, key, color]: [ReactNode, string, TokenPath] =
    s === 'none'
      ? [<MinusCircleOutlined key="i" />, 'none', 'color.textTertiary']
      : s === 'provisioning' || s === 'syncing' || (s === 'ready' && !testenv?.inSync)
        ? [<LoadingOutlined key="i" />, 'syncing', 'color.textSecondary']
        : s === 'ready'
          ? [<CheckCircleFilled key="i" />, 'synced', 'color.success']
          : s === 'blocked'
            ? [<ExclamationCircleFilled key="i" />, 'blocked', 'color.warning']
            : [<CloseCircleFilled key="i" />, 'failed', 'color.error']
  const label = (
    <span
      data-zk="sync-status"
      data-status={key}
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: tokens.space[1],
        fontSize: tokens.font.size.xs,
        color: cssVar('color.textSecondary'),
      }}
    >
      <span style={{ color: cssVar(color) }} aria-hidden="true">
        {icon}
      </span>
      {t(`builder.sync.${key}`)}
    </span>
  )
  return testenv?.lastError ? <Tooltip title={testenv.lastError}>{label}</Tooltip> : label
}

/** 工作室页头的应用名：应用名称（与左栏、工作台卡片一致，ADR-103），不用品牌标题。 */
export function studioTitle(a: { name?: string } | undefined, app: string): string {
  return a?.name || app
}

/** 页头的测试版入口：还没有测试版时引导到 "测试版" 页创建（不显示可点的 "打开测试版"），否则打开测试版站点。 */
export function TestEnvEntry({ app, testenv }: { app: string; testenv: TestEnvInfo | null | undefined }) {
  const { t } = useTranslation()
  const enc = encodeURIComponent(app)
  if (testenv !== undefined && (testenv?.status ?? 'none') === 'none') {
    return (
      <Link to={`/studio/${enc}/test`} tabIndex={-1} data-action="create-test">
        <Button>{t('builder.studio.createTest')}</Button>
      </Link>
    )
  }
  return (
    <a href={`/t/${enc}/`} target="_blank" rel="noreferrer" data-action="open-test">
      <Button
        icon={<ExportOutlined />}
        iconPlacement="end"
        style={{ borderColor: cssVar('color.envTest'), color: cssVar('color.envTestText') }}
      >
        <EnvBadge size="small" label={t('builder.studio.openTest')} />
      </Button>
    </a>
  )
}

/** 页头的次要入口（继续向导、测试版、正式版）：页头宽时逐个显示，窄时收进溢出菜单（ADR-139）。 */
export interface StudioLink {
  key: 'wizard' | 'test' | 'prod' | 'publish'
  href: string
  /** i18n 键。 */
  label: string
  /** 在新标签页打开（测试版、正式版站点）。 */
  external?: boolean
  /** 不可点（如没有草稿时的 "发布到正式版"）。 */
  disabled?: boolean
}

export function studioLinks(
  app: string,
  p: {
    launched: boolean
    info: boolean
    testenv: TestEnvInfo | null | undefined
    /** 手机宽度：页头放不下 "发布到正式版"，也收进溢出菜单（ADR-140）。 */
    narrow?: { hasDraft: boolean }
  },
): StudioLink[] {
  const enc = encodeURIComponent(app)
  const out: StudioLink[] = []
  if (!p.launched && p.info)
    out.push({ key: 'wizard', href: `/new?app=${enc}`, label: 'builder.studio.continueWizard' })
  if (p.testenv !== undefined && (p.testenv?.status ?? 'none') === 'none')
    out.push({ key: 'test', href: `/studio/${enc}/test`, label: 'builder.studio.createTest' })
  else out.push({ key: 'test', href: `/t/${enc}/`, label: 'builder.studio.openTest', external: true })
  if (p.launched) out.push({ key: 'prod', href: `/a/${enc}/`, label: 'builder.studio.openProd', external: true })
  if (p.narrow)
    out.push({
      key: 'publish',
      href: `/studio/${enc}/publish`,
      label: 'builder.studio.publish',
      ...(p.narrow.hasDraft ? {} : { disabled: true }),
    })
  return out
}

/** 页头应用名：可截断；应用标识不常驻显示，悬停名称时显示（ADR-140）。 */
export function StudioName({ name, app }: { name: string; app: string }) {
  return (
    <span
      className="zk-ellipsis"
      title={`${name}（${app}）`}
      style={{ minWidth: 0, fontSize: tokens.font.size.md, fontWeight: tokens.font.weight.semibold }}
    >
      {name}
    </span>
  )
}

/** 溢出菜单：默认由样式隐藏，页头容器变窄（如 AI 助手停靠后）时显示，次要入口同时隐藏。 */
export function StudioOverflow({ links }: { links: readonly StudioLink[] }) {
  const { t } = useTranslation()
  return (
    <Dropdown
      trigger={['click']}
      placement="bottomRight"
      menu={{
        items: links.map((l) => ({
          key: l.key,
          disabled: l.disabled,
          label: l.disabled ? (
            <span data-action={`overflow-${l.key}`}>{t(l.label)}</span>
          ) : l.external ? (
            <a href={l.href} target="_blank" rel="noreferrer" data-action={`overflow-${l.key}`}>
              {t(l.label)}
            </a>
          ) : (
            <Link to={l.href} data-action={`overflow-${l.key}`}>
              {t(l.label)}
            </Link>
          ),
        })),
      }}
    >
      <Button
        className="zk-studio-overflow"
        icon={<EllipsisOutlined />}
        aria-label={t('runtime.detail.more')}
        title={t('runtime.detail.more')}
        data-action="studio-more"
      />
    </Dropdown>
  )
}

/**
 * 手机宽度（< 768）下的构建工作室：设计器与测试版面板在手机上放不下，整页只给一句说明与返回 AI 首页的入口。
 * 不挂载设计器、也不读取草稿 / 测试版等结构数据。
 */
export function StudioDesktopOnly() {
  const { t } = useTranslation()
  return (
    <div
      data-page="studio-desktop-only"
      data-zk="studio-desktop-only"
      style={{ display: 'grid', placeItems: 'center', minHeight: '60vh' }}
    >
      <EmptyState
        illustration="start"
        title={t('builder.studio.desktopOnlyTitle')}
        description={t('builder.studio.desktopOnlyDesc')}
        action={
          <Link to="/" tabIndex={-1}>
            <Button type="primary" data-action="studio-desktop-only-home">
              {t('builder.studio.desktopOnlyHome')}
            </Button>
          </Link>
        }
      />
    </div>
  )
}

/**
 * 构建工作室外壳（第 12.11.3 节）：按本人在该应用的权限选择形态（ADR-229、232）。
 * 负责人 / 开发者为完整的构建工作室；只有业务管理员时为 "应用设置"（不读取草稿、测试版等结构信息）；
 * 两者都不是时只渲染页面，由路由守卫显示 "无权访问"。权限集加载前显示骨架，不发出结构类请求。
 * 手机宽度（< 768）整页降级为 "请在电脑上使用" 提示，不挂载设计器、不请求草稿 / 测试版（ADR-140、ADR-229）。
 */
export function StudioLayout() {
  const { app = '' } = useParams()
  const perms = usePermissionSet()
  // Hooks 必须先于条件返回调用；窄屏时应用信息查询也不发（enabled=false）
  const narrow = useMediaQuery(`(max-width: ${tokens.breakpoint.narrow - 1}px)`, false)
  const info = useAppInfo(app, !narrow)
  if (narrow) return <StudioDesktopOnly />
  if (perms === undefined) return <PageFallback />
  const access = appAccessOf(info.data ?? { key: app }, perms)
  if (access.develop) return <BuilderLayout />
  if (access.manage) return <AppSettingsLayout app={app} info={info.data} />
  return <Outlet />
}

/** 只有业务管理员时的 "应用设置" 外壳：应用名、"应用设置" 标记、打开应用；工作室根地址直接进入角色与成员。 */
function AppSettingsLayout({ app, info }: { app: string; info: AppItemV2 | undefined }) {
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const enc = encodeURIComponent(app)
  const name = studioTitle(info, app)
  if (/^\/studio\/[^/]+\/?$/.test(pathname)) return <Navigate to={`/studio/${enc}/roles`} replace />
  return (
    <div data-zk="studio" data-app={app} data-mode="settings">
      <div
        data-zk="studio-header"
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: tokens.space[3],
          paddingBottom: tokens.space[4],
          marginBottom: tokens.space[6],
          borderBottom: hairline(cssVar('color.split')),
        }}
      >
        <AppIcon
          name={name}
          icon={info?.branding?.icon}
          logo={info?.branding?.logo}
          color={info?.branding?.primaryColor}
          size={32}
        />
        <div style={{ minWidth: 0, display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
          <StudioName name={name} app={app} />
          <StatusTag value="settings" color="default" label={t('shell.appSettings')} />
        </div>
        <div style={{ flex: 1 }} />
        {/* 角色与成员 / 使用情况（ADR-291） */}
        <Link
          to={pathname.endsWith('/usage') ? `/studio/${enc}/roles` : `/studio/${enc}/usage`}
          data-action="settings-usage-toggle"
        >
          <Button>{pathname.endsWith('/usage') ? t('appRoles.title') : t('appUsage.navTitle')}</Button>
        </Link>
        {info?.launchedAt && (
          <a href={`/a/${enc}/`} target="_blank" rel="noreferrer" data-action="open-prod">
            <Button icon={<ExportOutlined />} iconPlacement="end">
              {t('builder.studio.openProd')}
            </Button>
          </a>
        )}
      </div>
      <Outlet />
    </div>
  )
}

/** 完整的构建工作室外壳：顶部条（应用、状态、测试版 / 正式版入口、同步状态、"发布到正式版"）+ 页面 + AI 助手。 */
function BuilderLayout() {
  const { t } = useTranslation()
  const { app = '' } = useParams()
  const { pathname } = useLocation()
  const info = useAppInfo(app)
  const draft = useDraft(app)
  const published = usePublished(app)
  const testenv = useTestEnv(app)
  const hasDraft = draft.data?.fromDraft ?? info.data?.hasDraft ?? false
  const a = info.data
  const name = studioTitle(a, app)
  const launched = !!a?.launchedAt
  const stage = a ? appStage(a) : undefined
  const changes = hasDraft ? versionChanges(draft.data?.version, published.data).length : 0
  const onPublish = pathname.endsWith('/publish')
  const enc = encodeURIComponent(app)
  // 手机宽度（工作室不是移动场景，但不能挤爆）：页头只留应用名与 "⋯"，发布也在菜单里（ADR-140）
  const phone = useMediaQuery(`(max-width: ${tokens.breakpoint.narrow - 1}px)`, false)
  return (
    <div data-zk="studio" data-app={app}>
      {/* 页头不换行（ADR-139）：容器查询按页头宽度把次要入口收进溢出菜单，"发布到正式版" 始终在同一行 */}
      <div
        data-zk="studio-header"
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: tokens.space[3],
          flexWrap: 'nowrap',
          paddingBottom: tokens.space[4],
          marginBottom: tokens.space[6],
          borderBottom: hairline(cssVar('color.split')),
        }}
      >
        <AppIcon
          name={name}
          icon={a?.branding?.icon}
          logo={a?.branding?.logo}
          color={a?.branding?.primaryColor}
          size={32}
        />
        <div style={{ minWidth: 0, flexShrink: 1, display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
          <StudioName name={name} app={app} />
          {stage && (
            <span className="zk-studio-tag" style={{ flex: 'none' }}>
              <StatusTag
                value={stage}
                dot
                color={launched ? 'green' : 'blue'}
                label={
                  launched && published.data?.versionNo
                    ? t('builder.studio.liveVersion', { version: published.data.versionNo })
                    : t(`zk.app.${stage}`)
                }
              />
            </span>
          )}
        </div>
        <div style={{ flex: 1 }} />
        <span className="zk-studio-tertiary" style={{ flex: 'none', whiteSpace: 'nowrap' }}>
          <SyncStatus testenv={testenv.data} />
        </span>
        {/* 助手入口停靠在操作栏（不用右下角悬浮按钮：会遮挡页面底部右侧的按钮，如测试版页的 "邀请"） */}
        {!pathname.endsWith('/build') && (
          <span className="zk-studio-assistant" style={{ flex: 'none' }}>
            <AssistantLauncher app={app} placement="header" />
          </span>
        )}
        <span className="zk-studio-secondary">
          {!launched && a && (
            <Link to={`/new?app=${enc}`} tabIndex={-1}>
              <Button>{t('builder.studio.continueWizard')}</Button>
            </Link>
          )}
          <TestEnvEntry app={app} testenv={testenv.data} />
          {launched && (
            <a href={`/a/${enc}/`} target="_blank" rel="noreferrer" data-action="open-prod">
              <Button icon={<ExportOutlined />} iconPlacement="end">
                {t('builder.studio.openProd')}
              </Button>
            </a>
          )}
        </span>
        <StudioOverflow
          links={studioLinks(app, {
            launched,
            info: !!a,
            testenv: testenv.data,
            ...(phone && !onPublish ? { narrow: { hasDraft } } : {}),
          })}
        />
        {!onPublish &&
          !phone &&
          (hasDraft ? (
            <Link to={`/studio/${enc}/publish`} tabIndex={-1}>
              <Badge count={changes} size="small" offset={[-4, 4]}>
                <Button type="primary" icon={<RocketOutlined />} data-action="go-publish">
                  {t('builder.studio.publish')}
                </Button>
              </Badge>
            </Link>
          ) : (
            <Tooltip title={t('builder.studio.noDraft')}>
              <Button type="primary" icon={<RocketOutlined />} disabled data-action="go-publish">
                {t('builder.studio.publish')}
              </Button>
            </Tooltip>
          ))}
      </div>
      <Outlet />
    </div>
  )
}
