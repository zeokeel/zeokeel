import type { AppItem, AppItemV2 } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { AppIcon, cssVar, EmptyState, hairline, tokens } from '@zeokeel/ui'
import { Button, Grid, Skeleton } from 'antd'
import { Link } from 'react-router'
import type { SiteStatus } from './logic.ts'

interface StatusText {
  title: string
  desc: string
  retry?: boolean
  illustration: 'apps' | 'start' | 'error' | 'search'
}

const TEXT: Partial<Record<SiteStatus, StatusText>> = {
  forbidden: { title: 'site.status.forbiddenTitle', desc: 'site.status.forbiddenDesc', illustration: 'apps' },
  not_found: { title: 'states.site.notFoundTitle', desc: 'states.site.notFoundDesc', illustration: 'search' },
  not_test_member: {
    title: 'site.status.notTestMemberTitle',
    desc: 'site.status.notTestMemberDesc',
    illustration: 'apps',
  },
  test_missing: { title: 'states.site.testMissingTitle', desc: 'states.site.testMissingDesc', illustration: 'start' },
  test_not_found: {
    title: 'states.site.testNotFoundTitle',
    desc: 'states.site.testNotFoundDesc',
    illustration: 'search',
  },
  unlaunched: { title: 'site.status.unlaunchedTitle', desc: 'site.status.unlaunchedDesc', illustration: 'start' },
  unavailable: {
    title: 'site.status.unavailableTitle',
    desc: 'site.status.unavailableDesc',
    retry: true,
    illustration: 'error',
  },
  error: { title: 'site.status.errorTitle', desc: 'site.status.errorDesc', retry: true, illustration: 'error' },
}

export interface SiteStatusPageProps {
  status: SiteStatus
  /** 应用标识（只用于链接，不显示）。 */
  app: string
  onRetry?: () => void
}

/**
 * 站点状态页（第 12.12.1 节、ADR-133）：应用不存在、无权限、非测试成员、测试版尚未创建（管理员可去创建）、
 * 尚未发布、不可用时给出说明与去处。加载中由 SiteLoadingShell 显示外壳。
 */
export function SiteStatusPage({ status, app, onRetry }: SiteStatusPageProps) {
  const { t } = useTranslation()
  const text = TEXT[status]
  if (!text) return <SiteLoadingShell />
  const myApps = (
    <Link to="/">
      <Button type={status === 'test_missing' ? 'default' : 'primary'}>{t('site.status.myApps')}</Button>
    </Link>
  )
  return (
    <main
      data-zk="site-status"
      data-status={status}
      style={{ minHeight: '100vh', display: 'grid', placeItems: 'center', padding: tokens.layout.pagePadding }}
    >
      <EmptyState
        size="large"
        illustration={text.illustration}
        title={t(text.title)}
        description={t(text.desc)}
        action={
          status === 'test_missing' ? (
            <Link to={`/studio/${encodeURIComponent(app)}/test`}>
              <Button type="primary">{t('states.site.createTest')}</Button>
            </Link>
          ) : (
            myApps
          )
        }
        {...(status === 'test_missing'
          ? { secondary: myApps }
          : text.retry && onRetry
            ? { secondary: <Button onClick={onRetry}>{t('site.status.retry')}</Button> }
            : {})}
      />
    </main>
  )
}

/**
 * 进入应用站点时的加载外壳（ADR-133）：先渲染顶栏（应用名与图标取自工作台已缓存的应用列表）与侧栏，
 * 只有内容区是骨架，避免整屏骨架的 "白屏闪一下"。
 */
export function SiteLoadingShell({ app }: { app?: AppItem | undefined }) {
  const b = (app as AppItemV2 | undefined)?.branding
  const title = b?.title || app?.name
  // 窄屏（< 768px）的站点不显示侧栏（与 SiteLayout 一致）
  const narrow = Grid.useBreakpoint().md === false
  return (
    <div data-zk="site-loading" style={{ minHeight: '100vh', display: 'flex', flexDirection: 'column' }}>
      <header
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: tokens.space[3],
          height: tokens.layout.headerHeight,
          flex: 'none',
          paddingInline: tokens.space[5],
          background: cssVar('color.bgContainer'),
          borderBottom: hairline(cssVar('color.split')),
        }}
      >
        {title ? (
          <>
            <AppIcon
              name={title}
              icon={b?.icon ?? null}
              logo={b?.logo ?? null}
              {...(b?.primaryColor ? { color: b.primaryColor } : {})}
              size={32}
            />
            <span style={{ fontWeight: tokens.font.weight.semibold, fontSize: tokens.font.size.md }}>{title}</span>
          </>
        ) : (
          <Skeleton.Input active size="small" style={{ width: 160 }} />
        )}
      </header>
      <div style={{ display: 'flex', flex: 1, minHeight: 0 }}>
        {!narrow && (
          <aside
            data-zk="site-loading-sider"
            className="zk-site-loading-sider"
            style={{
              width: tokens.layout.siderWidth,
              flex: 'none',
              padding: tokens.space[4],
              background: cssVar('color.bgSider'),
              borderRight: hairline(cssVar('color.split')),
            }}
          >
            <Skeleton active title={false} paragraph={{ rows: 6, width: ['70%', '55%', '60%', '45%', '65%', '50%'] }} />
          </aside>
        )}
        <div style={{ flex: 1, minWidth: 0, padding: tokens.layout.pagePadding }}>
          <Skeleton.Input active style={{ width: 200, marginBottom: tokens.space[6] }} />
          <Skeleton active paragraph={{ rows: 8 }} />
        </div>
      </div>
    </div>
  )
}
