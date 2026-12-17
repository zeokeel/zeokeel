import { useTranslation } from '@zeokeel/i18n'
import { isAppDeveloper, useManifest, useSiteBase, useSiteEnv } from '@zeokeel/renderer'
import { EmptyState } from '@zeokeel/ui'
import { List, SearchBar } from 'antd-mobile'
import { useNavigate, useParams } from 'react-router'
import { useCapabilities } from '../hooks.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { mobileNav } from '../list/model.ts'
import { useAppAccess } from '../permissions.ts'
import { searchPath } from '../records/search.ts'
import { useApps } from './AppsPage.tsx'

/** /a/:app（测试版 /t/:app）：应用首页，按 Navigation 列出入口（第 5.12 节；分组平铺显示）。 */
export function AppHomePage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const navigate = useNavigate()
  const m = useManifest(app)
  const base = useSiteBase(app)
  const apps = useApps()
  const access = useAppAccess(
    app,
    apps.data?.find((a) => a.key === app),
  )
  const env = useSiteEnv()
  // 应用内检索（ADR-117）：有 <app>.search 时首页顶部显示检索框
  const canSearch = !!useCapabilities(app)?.has(`${app}.search`)
  // 站点标题取 branding.title（第 12.6 节）；旧后端没有 app 字段时取应用名
  const title = m.data?.app?.branding.title ?? apps.data?.find((a) => a.key === app)?.name ?? app
  const items = m.data ? mobileNav(app, m.data, base) : []
  const groups = [...new Set(items.map((i) => i.group ?? ''))]
  return (
    <Page title={title} back={false}>
      {canSearch && (
        <div className="m-toolbar">
          <SearchBar
            className="m-toolbar-search"
            data-site-search
            placeholder={t('recordOps.search.placeholder')}
            onSearch={(v) => navigate(searchPath(app, v, env))}
          />
        </div>
      )}
      {m.error && <ErrorView error={m.error} onRetry={() => void m.refetch()} />}
      {m.isPending && <Loading />}
      {m.data && items.length === 0 && (
        // 应用管理员：页面要在电脑上的构建工作室中设计（ADR-133）
        <EmptyState
          illustration="apps"
          {...(isAppDeveloper(access.develop, m.data.app?.actAs)
            ? { title: t('states.site.noPagesAdminTitle'), description: t('states.site.noPagesAdminMobileDesc') }
            : { title: t('app.noPages'), description: t('app.noPagesHint') })}
        />
      )}
      {groups.map((g) => (
        <List key={g || '_'} header={g || undefined}>
          {items
            .filter((i) => (i.group ?? '') === g)
            .map((i) => (
              <List.Item key={i.key} onClick={() => navigate(i.to)}>
                {i.label ??
                  (i.builtin
                    ? t(
                        `nav.${i.builtin === 'my_tasks' ? 'myTasks' : i.builtin === 'my_approvals' ? 'myApprovals' : 'notifications'}`,
                      )
                    : i.key)}
              </List.Item>
            ))}
        </List>
      ))}
    </Page>
  )
}
