import { CheckSquareOutlined, SearchOutlined, SettingOutlined, ToolOutlined } from '@ant-design/icons'
import { type QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import { ApiError, type AppItemV2, type ApprovalListTasksOutput, actAsStore } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  isAppKey,
  NavigationMenu,
  navEntries,
  type SiteAppInfo,
  SiteEnvProvider,
  siteBase,
  useApiClient,
  useDocumentBranding,
  useManifest,
  usePermissionSet,
} from '@zeokeel/renderer'
import { AppIcon, cssVar, EnvBadge, tokens, ZkBrandScope } from '@zeokeel/ui'
import { Badge, Button, type MenuProps, Space, Typography } from 'antd'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, Outlet, useLocation, useNavigate, useParams } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { usePreferences } from '../../shared/preferences.ts'
import { createQueryClient } from '../../shared/queryClient.ts'
import { useRecordRecent } from '../../shared/recent.ts'
import { appAccessOf } from '../../shared/workbenchLogic.ts'
import { BackToAi, ShellFrame } from '../../shell/ShellFrame.tsx'
import { adminEntryHref } from '../../shell/shellNav.ts'
import type { UserMenuProps } from '../../shell/UserMenu.tsx'
import { useCapabilities, useNav } from '../useNav.ts'
import {
  isAppDeveloper,
  loginHref,
  mobileHref,
  recordTitle,
  type SiteEnv,
  type SiteStatus,
  siteDensity,
  siteRecentEntry,
  siteSider,
  siteStatus,
} from './logic.ts'
import { SiteAssistantButton } from './SiteAssistant.tsx'
import { MobileSuggestion, useMobileSuggestion } from './SiteNarrow.tsx'
import { SiteLoadingShell, SiteStatusPage } from './SiteStatusPage.tsx'
import { useSwitchAppItems } from './SwitchApp.tsx'
import { TestBanner } from './TestBanner.tsx'

/**
 * 测试版站点使用独立的查询缓存：与正式版同一能力 ID 的数据互不混用（第 6.20 节）；
 * 切换角色视角时整体重置。
 */
let testClient: QueryClient | undefined
function testQueryClient(): QueryClient {
  testClient ??= createQueryClient()
  return testClient
}

/** /a/:app/*（正式版）与 /t/:app/*（测试版）的根布局（第 12.12 节）。 */
export function SiteShell({ env }: { env: SiteEnv }) {
  const content = (
    <SiteEnvProvider env={env}>
      <SiteFrame env={env} />
    </SiteEnvProvider>
  )
  return env === 'test' ? <QueryClientProvider client={testQueryClient()}>{content}</QueryClientProvider> : content
}

export function SiteShellProd() {
  return <SiteShell env="prod" />
}

export function SiteShellTest() {
  return <SiteShell env="test" />
}

/** 测试版预检（<app>.testenv.get，仅负责人 / 开发者可调用）的错误 → 站点状态。 */
function testEnvErrorStatus(error: unknown): SiteStatus {
  if (error instanceof ApiError) {
    if (error.code === 'forbidden') return 'not_test_member'
    if (error.code === 'not_found' || error.code === 'invalid_input') return 'test_not_found'
    if (error.code === 'unavailable') return 'unavailable'
  }
  return 'error'
}

function SiteFrame({ env }: { env: SiteEnv }) {
  const { app = '' } = useParams()
  const navigate = useNavigate()
  const location = useLocation()
  const client = useApiClient()
  const validApp = isAppKey(app)
  const isTest = env === 'test'
  // 平台应用列表（工作台已缓存）：加载外壳的应用名与图标
  const appsQ = useApps()
  const listed = appsQ.data?.find((a) => a.key === app) as AppItemV2 | undefined
  const perms = usePermissionSet()
  // 本人在该应用的入口权限（platform.me.permissions.apps[]，ADR-232）：区分 "测试版尚未创建"、工作室 / 应用设置入口
  const access = appAccessOf(listed ?? { key: app }, perms)
  // 权限与应用列表都到齐后才判定 develop（否则负责人会先被当成普通访客）
  const accessReady = perms !== undefined && !appsQ.isPending
  // 测试版预检（ADR-133、第八轮审计）：<app>.testenv.get 只有负责人 / 开发者能调用（authz 的 testenv.* 规则），
  // 所以只对开发者先查测试环境是否存在——没有测试版时不请求 <app>.ui.manifest（避免加载即 404）；
  // 普通访客不发这个请求（会 403），仍由 <app>.ui.manifest 区分成员 / 非成员 / 测试版不存在。
  const precheck = isTest && validApp && access.develop === true
  const testEnv = useQuery({
    queryKey: ['site-testenv', app],
    enabled: precheck,
    retry: false,
    // env: 'prod'：测试版站点里的请求默认带 ZeoKeel-Env: test 头，而 testenv.get 只在正式版作用域存在
    // （带测试版头会找不到能力 → 404）；这里显式按正式版作用域调用，不带角色视角
    queryFn: ({ signal }) => client.call<{ status?: string }>(`${app}.testenv.get`, {}, { signal, env: 'prod' }),
  })
  // 开发者在测试版预检确认 "没有测试版" 时不请求 ui.manifest（否则仍会 404）；预检为其他状态时才读清单
  const showManifest =
    !isTest || (accessReady && (access.develop !== true || (testEnv.isSuccess && testEnv.data?.status !== 'none')))
  const manifest = useManifest(app, { enabled: validApp && showManifest })
  const info = manifest.data?.app
  const computeStatus = (): SiteStatus => {
    if (!validApp) return isTest ? 'test_not_found' : 'not_found'
    const fromManifest = (): SiteStatus =>
      siteStatus({
        env,
        loading: manifest.isPending,
        error: manifest.error ?? undefined,
        ...(info ? { app: info } : {}),
        develop: access.develop,
      })
    if (!isTest) return fromManifest()
    if (!accessReady) return 'loading'
    if (access.develop !== true) return fromManifest()
    if (testEnv.isError) return testEnvErrorStatus(testEnv.error)
    if (testEnv.isPending) return 'loading'
    if (testEnv.data?.status === 'none') return 'test_missing'
    return fromManifest()
  }
  const status = computeStatus()

  useEffect(() => {
    if (status === 'unauthenticated') navigate(loginHref(location.pathname, location.search), { replace: true })
  }, [status, navigate, location.pathname, location.search])
  useDocumentBranding(status === 'ok' ? info : undefined)
  useSiteRecent(env, app, status === 'ok' ? info : undefined, manifest.data?.objects)

  if (status !== 'ok' || !info) {
    if (status === 'loading' || status === 'unauthenticated') return <SiteLoadingShell app={listed} />
    return (
      <SiteStatusPage
        status={status}
        app={app}
        onRetry={() => void (precheck ? testEnv.refetch() : manifest.refetch())}
      />
    )
  }
  const develop = isAppDeveloper(access.develop, info.actAs)
  return <SiteLayout env={env} app={app} info={info} develop={develop} manage={access.manage} />
}

/** 路由变化时记入工作台的"最近访问"（第 12.11.2 节）；偏好读到之后才写，避免覆盖已有列表，同一条不重复写。 */
function useSiteRecent(
  env: SiteEnv,
  app: string,
  info: SiteAppInfo | undefined,
  objects?: Record<string, { title?: string; titleField?: string }>,
) {
  const { pathname } = useLocation()
  const prefs = usePreferences()
  const record = useRecordRecent()
  const last = useRef('')
  const titles = useMemo(
    () => Object.fromEntries(Object.entries(objects ?? {}).map(([k, o]) => [k, o.title ?? k])),
    [objects],
  )
  // 记录详情：读取记录页已加载的记录（渲染器的查询键 ['get', app, object, id]，只观察缓存、不另行请求），用标题字段作为显示名
  const base = siteRecentEntry(pathname, app, env, '', titles)
  const rec = useQuery<Record<string, unknown>>({
    queryKey: ['get', app, base?.object, base?.id],
    enabled: false,
  })
  const recTitle = base?.object ? recordTitle(rec.data, objects?.[base.object]?.titleField) : undefined
  useEffect(() => {
    if (!info || !prefs.isSuccess) return
    const e = siteRecentEntry(pathname, app, env, info.branding.title, titles, recTitle)
    if (!e) return
    const key = `${e.env}/${e.app}/${e.object ?? ''}/${e.id ?? ''}/${e.title}`
    if (key === last.current) return
    last.current = key
    record(e)
  }, [pathname, app, env, info, titles, recTitle, prefs.isSuccess, record])
}

interface LayoutProps {
  env: SiteEnv
  app: string
  info: SiteAppInfo
  /** 负责人或开发者：测试版工具条、"进入构建工作室"。 */
  develop: boolean
  /** 负责人或业务管理员：只有业务管理员时用户菜单为 "应用设置"。 */
  manage: boolean
}

function SiteLayout({ env, app, info, develop, manage }: LayoutProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const location = useLocation()
  const manifest = useManifest(app)
  const prefs = usePreferences().data
  // < 768：页面顶部提示改用手机版（第 12.12.5 节）；侧栏常驻与抽屉由统一外壳按宽度切换（ADR-424）
  const narrow = siteSider(useViewportWidth()).mode === 'drawer'
  const [suggestMobile, dismissMobile] = useMobileSuggestion()
  const adminHref = adminEntryHref(useNav('platform-admin'))
  const user = useSiteUserMenu(app, env, develop, manage)

  const b = info.branding
  const base = siteBase(app, env)
  const entries = useMemo(() => (manifest.data ? navEntries(app, manifest.data, base) : []), [app, manifest.data, base])
  const here = location.pathname + location.search
  const caps = useCapabilities(app)
  const density = siteDensity(b.density, typeof prefs?.density === 'string' ? prefs.density : undefined)
  // 业务应用页面也在统一外壳内（ADR-424）：侧栏中部为 "返回 AI"、应用标识与操作、应用导航；
  // 品牌声明的顶部导航（navLayout: top）同样放在侧栏
  const sideNav = (close: () => void) => {
    const go = (to: string) => {
      close()
      navigate(to)
    }
    return (
      <>
        <BackToAi onClick={close} />
        <div className="zk-site-head" data-zk="site-app-head">
          <Link to={base} className="zk-site-head-link" onClick={close} title={b.title}>
            <AppIcon name={b.title} icon={info.icon ?? null} logo={b.logo ?? null} color={b.primaryColor} size={28} />
            <Typography.Text strong ellipsis style={{ minWidth: 0 }}>
              {b.title}
            </Typography.Text>
            {env === 'test' && <EnvBadge size="small" />}
          </Link>
          <SiteActions env={env} app={app} base={base} caps={caps} onNavigate={close} />
        </div>
        <nav aria-label={b.title} data-zk="site-sider" style={{ paddingBlock: tokens.space[1] }}>
          <NavigationMenu entries={entries} selected={here} onNavigate={go} collapsed={false} />
          {caps?.has(`${app}.approval.list_tasks`) && !hasTodoEntry(entries) && (
            <NavigationMenu
              entries={[
                { key: 'site:todo', label: t('site.todo'), to: `${base}/approvals?tab=tasks`, icon: 'check-square' },
              ]}
              selected={here}
              onNavigate={go}
              collapsed={false}
            />
          )}
        </nav>
      </>
    )
  }

  return (
    <ZkBrandScope branding={{ primaryColor: b.primaryColor }} density={density}>
      <div data-zk="site-shell" data-env={env} data-narrow={narrow}>
        <ShellFrame
          label={b.title}
          nav={sideNav}
          adminHref={adminHref}
          user={user}
          {...(env === 'test' ? { banner: <TestBanner app={app} info={info} admin={develop} /> } : {})}
          {...(b.footer
            ? {
                footer: (
                  <footer
                    style={{
                      textAlign: 'center',
                      color: cssVar('color.textTertiary'),
                      fontSize: tokens.font.size.xs,
                      paddingBlock: tokens.space[4],
                    }}
                  >
                    {b.footer}
                  </footer>
                ),
              }
            : {})}
        >
          {narrow && suggestMobile && (
            <MobileSuggestion href={mobileHref(location.pathname, location.search)} onDismiss={dismissMobile} />
          )}
          <Outlet />
        </ShellFrame>
      </div>
    </ZkBrandScope>
  )
}

/** 当前视口宽度（随窗口缩放更新）。 */
function useViewportWidth(): number {
  const [w, setW] = useState(() => window.innerWidth)
  useEffect(() => {
    const on = () => setW(window.innerWidth)
    window.addEventListener('resize', on)
    return () => window.removeEventListener('resize', on)
  }, [])
  return w
}

function hasTodoEntry(entries: ReturnType<typeof navEntries>): boolean {
  return entries.some((e) => e.builtin === 'my_tasks' || (e.children ? hasTodoEntry(e.children) : false))
}

/**
 * 业务应用的个人菜单追加项（第 12.12.2 节）：本应用的个人设置、切换应用、进入构建工作室 / 应用设置；
 * 退出前清除 "以…身份查看"。
 */
function useSiteUserMenu(app: string, env: SiteEnv, develop: boolean, manage: boolean): UserMenuProps {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const switchItems = useSwitchAppItems(app, t)
  const base = siteBase(app, env)
  const studio = `/studio/${encodeURIComponent(app)}`
  const paths: Record<string, string> = {
    'site:settings': `${base}/me`,
    // 负责人 / 开发者 "进入构建工作室"；只有业务管理员 "应用设置"（角色与成员、运行记录，第 20.6.2 节）
    'site:studio': studio,
    'site:app-settings': `${studio}/roles`,
  }
  const extraItems: NonNullable<MenuProps['items']> = [
    { type: 'divider' },
    { key: 'site:settings', icon: <SettingOutlined />, label: t('site.settings') },
    ...switchItems,
    ...(develop
      ? [{ key: 'site:studio', icon: <ToolOutlined />, label: t('site.studio') }]
      : manage
        ? [{ key: 'site:app-settings', icon: <ToolOutlined />, label: t('site.appSettings') }]
        : []),
  ]
  return {
    placement: 'topLeft',
    extraItems,
    onExtra: (key) => {
      if (key.startsWith('switch:')) {
        navigate(`/a/${encodeURIComponent(key.slice(7))}`)
        return true
      }
      const to = paths[key]
      if (to) navigate(to)
      return to !== undefined
    },
    beforeLogout: () => actAsStore.set(app, undefined),
  }
}

/** 应用标识右侧：问数据（第 14.10 节）、检索、待办（带数量）。 */
function SiteActions({
  env,
  app,
  base,
  caps,
  onNavigate,
}: {
  env: SiteEnv
  app: string
  base: string
  caps: ReadonlySet<string> | undefined
  onNavigate: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const canTodo = caps?.has(`${app}.approval.list_tasks`) ?? false
  const todo = useQuery({
    queryKey: [app, 'approval.list_tasks', 'pending-count'],
    enabled: canTodo,
    queryFn: ({ signal }) =>
      client.call<ApprovalListTasksOutput>(`${app}.approval.list_tasks`, { status: 'pending', limit: 100 }, { signal }),
  })
  const pending = todo.data?.items.length ?? 0
  const go = (to: string) => {
    onNavigate()
    navigate(to)
  }
  return (
    <Space size={0} style={{ flex: 'none' }}>
      <SiteAssistantButton app={app} env={env} compact />
      {caps?.has(`${app}.search`) && (
        <Button
          type="text"
          icon={<SearchOutlined />}
          aria-label={t('site.search')}
          title={t('site.search')}
          onClick={() => go(`${base}/search`)}
        />
      )}
      {canTodo && (
        <Badge count={pending} overflowCount={99} size="small" offset={[-4, 4]}>
          <Button
            type="text"
            icon={<CheckSquareOutlined />}
            aria-label={t('site.todo')}
            title={t('site.todo')}
            onClick={() => go(`${base}/approvals?tab=tasks`)}
          />
        </Badge>
      )}
    </Space>
  )
}
