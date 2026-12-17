import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type AppItemV2, shouldRetryQuery } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  type SiteEnvName,
  SiteEnvProvider,
  siteBase,
  siteStatus,
  useDocumentBranding,
  useManifest,
} from '@zeokeel/renderer'
import { EmptyState, EnvBadge, EnvBand, type IllustrationName, mobileThemeVars, themeTokens } from '@zeokeel/ui'
import { Button, SafeArea, TabBar } from 'antd-mobile'
import { type CSSProperties, useEffect } from 'react'
import { Outlet, useLocation, useNavigate, useParams } from 'react-router'
import { SiteAsk } from '../assistant/SiteAsk.tsx'
import { OfflineSync } from '../drafts/OfflineSync.tsx'
import { siteTabs } from '../list/model.ts'
import { useApps } from '../pages/AppsPage.tsx'
import { loginPath } from '../paths.ts'
import { useAppAccess } from '../permissions.ts'
import { mobileThemeCss, useMobileScheme } from '../theme.tsx'
import { HomeIcon, ListIcon, TodoIcon, UserIcon } from './icons.tsx'
import { Loading } from './Page.tsx'
import { TabLink } from './TabLink.tsx'

/** 测试版站点使用独立的查询缓存（与正式版数据互不混用，第 6.20 节）。 */
let testClient: QueryClient | undefined
function testQueryClient(): QueryClient {
  testClient ??= new QueryClient({
    defaultOptions: { queries: { staleTime: 30_000, refetchOnWindowFocus: false, retry: shouldRetryQuery } },
  })
  return testClient
}

/** /a/:app/*（正式版）与 /t/:app/*（测试版）的移动端站点外壳：branding 主色与标题、测试版标识、底部标签栏（第 12.6 节）。 */
export function MobileSite({ env }: { env: SiteEnvName }) {
  const content = (
    <SiteEnvProvider env={env}>
      <SiteFrame env={env} />
    </SiteEnvProvider>
  )
  return env === 'test' ? <QueryClientProvider client={testQueryClient()}>{content}</QueryClientProvider> : content
}

export const MobileSiteProd = () => <MobileSite env="prod" />
export const MobileSiteTest = () => <MobileSite env="test" />

const STATUS_TEXT = {
  forbidden: 'mobile.site.forbidden',
  not_found: 'states.site.notFoundTitle',
  not_test_member: 'mobile.site.notTestMember',
  test_missing: 'states.site.testMissingTitle',
  test_not_found: 'states.site.testNotFoundTitle',
  unlaunched: 'mobile.site.unlaunched',
  unavailable: 'mobile.site.unavailable',
  error: 'mobile.site.unavailable',
} as const

/** 站点状态页的插画：找不到 → 搜索；没有权限 / 不可用 → 错误；尚未发布 / 测试版未创建 → 应用。 */
const STATUS_ART: Record<keyof typeof STATUS_TEXT, IllustrationName> = {
  forbidden: 'error',
  not_found: 'search',
  not_test_member: 'error',
  test_missing: 'apps',
  test_not_found: 'search',
  unlaunched: 'apps',
  unavailable: 'error',
  error: 'error',
}

function SiteFrame({ env }: { env: SiteEnvName }) {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { pathname, search } = useLocation()
  const scheme = useMobileScheme()
  const m = useManifest(app)
  const info = m.data?.app
  // 测试版不存在时区分应用管理员（"测试版尚未创建"，ADR-133）
  const listed = useApps().data?.find((a) => a.key === app) as AppItemV2 | undefined
  const access = useAppAccess(app, listed)
  const status = siteStatus({
    env,
    loading: m.isPending,
    error: m.error ?? undefined,
    ...(info ? { app: info } : {}),
    develop: access.develop,
  })
  useEffect(() => {
    if (status === 'unauthenticated') navigate(loginPath(pathname + search), { replace: true })
  }, [status, navigate, pathname, search])
  useDocumentBranding(status === 'ok' ? info : undefined)

  if (status === 'loading' || status === 'unauthenticated') return <Loading />
  if (status !== 'ok' || !info || !m.data) {
    const key = status === 'ok' ? 'error' : status
    return (
      <div className="m-status-page" data-zk="m-site-status" data-status={key}>
        <EmptyState
          illustration={STATUS_ART[key]}
          title={t(STATUS_TEXT[key])}
          {...(status === 'test_missing' ? { description: t('states.site.testMissingMobileDesc') } : {})}
          action={
            <Button color="primary" onClick={() => navigate('/')}>
              {t('mobile.site.myApps')}
            </Button>
          }
        />
      </div>
    )
  }
  const base = siteBase(app, env)
  const tabs = siteTabs(app, m.data, base)
  const active = tabs.find((x) => x.to === pathname)
  // 主色：DSL 中已按 ^#[0-9A-Fa-f]{6}$ 校验；antd-mobile 以 CSS 变量取主色（暗色下向白色提亮，ADR-147）
  const branding = { primaryColor: info.branding.primaryColor }
  const brand = {
    '--adm-color-primary': mobileThemeVars(themeTokens(scheme), branding)['--adm-color-primary'],
  } as CSSProperties
  return (
    <div style={brand} data-env={env} data-zk="m-site" className={active ? 'm-tabs-layout' : undefined}>
      {/* 设计 token 与 antd-mobile 的 CSS 变量（当前明暗方案），主色取 branding；弹层在 body 下同样生效 */}
      <style>{mobileThemeCss(scheme, branding)}</style>
      {env === 'test' && (
        <div className="m-env">
          <EnvBand />
          <div className="m-env-bar">
            <EnvBadge size="small" />
            <span className="m-env-title">{info.branding.title}</span>
            {info.actAs && <span>· {info.actAs}</span>}
          </div>
        </div>
      )}
      <div className={active ? 'm-tabs-content' : undefined}>
        <Outlet />
        <OfflineSync />
      </div>
      {/* 问助理（ADR-263）：个人助理可用时右下角浮动按钮，页面上下文随第一条消息发送 */}
      <SiteAsk app={app} />
      {active && (
        <nav className="m-tabbar" aria-label={t('mobile.tabbarLabel')}>
          <TabBar activeKey={active.to} onChange={(k) => navigate(k)} safeArea={false}>
            {tabs.map((x) => (
              <TabBar.Item
                key={x.to}
                title={
                  <TabLink to={x.to}>
                    {x.kind === 'nav' ? x.label : t(x.kind === 'home' ? 'mobile.site.home' : `mobile.tab.${x.kind}`)}
                  </TabLink>
                }
                icon={
                  x.kind === 'home' ? (
                    <HomeIcon />
                  ) : x.kind === 'todo' ? (
                    <TodoIcon />
                  ) : x.kind === 'me' ? (
                    <UserIcon />
                  ) : (
                    <ListIcon />
                  )
                }
              />
            ))}
          </TabBar>
          <SafeArea position="bottom" />
        </nav>
      )}
    </div>
  )
}
