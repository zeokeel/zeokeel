import { useTranslation } from '@zeokeel/i18n'
import {
  filterFromSearch,
  homeTarget,
  isAppDeveloper,
  ObjectDetailPage,
  ObjectFormPage,
  ObjectListPage,
  useManifest,
  usePermissionSet,
  useSiteBase,
  ViewPage,
} from '@zeokeel/renderer'
import { EmptyState, errorText } from '@zeokeel/ui'
import { Alert, Button, Card, Skeleton } from 'antd'
import { useEffect } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { appAccessOf } from '../../shared/workbenchLogic.ts'
import { prefillFromSearch, relatedCreatePath } from './logic.ts'
import { recordExtensions } from './RecordExtensions.tsx'

const enc = encodeURIComponent

/** 应用站点中对象列表的地址（正式版 /a/<key>，测试版 /t/<key>，第 12.12 节）。 */
function useObjectPath(app: string): (object: string) => string {
  const base = useSiteBase(app)
  return (object: string) => `${base}/objects/${enc(object)}`
}

/** 站点首页：按 branding.home（Navigation 第一项、我的待办或指定视图，第 12.12.2 节）跳转。 */
export function AppHomePage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const navigate = useNavigate()
  const manifest = useManifest(app)
  const base = useSiteBase(app)
  const perms = usePermissionSet()
  const m = manifest.data
  const first = m ? homeTarget(app, m, m.app?.branding.home, base) : undefined
  useEffect(() => {
    if (first) navigate(first, { replace: true })
  }, [first, navigate])
  if (manifest.error) return <Alert type="error" showIcon title={errorText(t, manifest.error)} />
  if (!manifest.data || first) return <Skeleton active />
  return (
    <Card>
      <NoPagesState app={app} admin={isAppDeveloper(appAccessOf({ key: app }, perms).develop, m?.app?.actAs)} />
    </Card>
  )
}

/** 应用没有可访问的页面：应用管理员去构建工作室设计页面，使用者请管理员分配角色（ADR-133）。 */
export function NoPagesState({ app, admin }: { app: string; admin: boolean }) {
  const { t } = useTranslation()
  if (!admin) return <EmptyState illustration="apps" title={t('app.noPages')} description={t('app.noPagesHint')} />
  return (
    <EmptyState
      illustration="start"
      title={t('states.site.noPagesAdminTitle')}
      description={t('states.site.noPagesAdminDesc')}
      action={
        <Link to={`/studio/${enc(app)}/pages`}>
          <Button type="primary">{t('states.site.designPages')}</Button>
        </Link>
      }
    />
  )
}

export function ViewRoute() {
  const { app = '', view = '' } = useParams()
  const navigate = useNavigate()
  const objectPath = useObjectPath(app)
  return (
    <ViewPage
      key={`${app}/${view}`}
      app={app}
      view={view}
      onOpen={(object, id) => navigate(`${objectPath(object)}/${enc(id)}`)}
      onCreate={(object) => navigate(`${objectPath(object)}/new`)}
      hrefFor={(object, id) => `${objectPath(object)}/${enc(id)}`}
      onEdit={(object, id) => navigate(`${objectPath(object)}/${enc(id)}/edit`)}
    />
  )
}

export function ObjectListRoute() {
  const { app = '', object = '' } = useParams()
  const navigate = useNavigate()
  const objectPath = useObjectPath(app)
  const [search] = useSearchParams()
  // 对话里列表卡片的 "在应用中查看全部" 带助理的查询条件（ADR-275）
  const initialFilter = filterFromSearch(search)
  return (
    <ObjectListPage
      key={`${app}/${object}/${search.get('filter') ?? ''}`}
      app={app}
      object={object}
      {...(initialFilter !== undefined ? { initialFilter } : {})}
      onCreate={() => navigate(`${objectPath(object)}/new`)}
      hrefFor={(id) => `${objectPath(object)}/${enc(id)}`}
      onEdit={(id) => navigate(`${objectPath(object)}/${enc(id)}/edit`)}
      onOpen={(row) => {
        if (typeof row.id === 'string') navigate(`${objectPath(object)}/${enc(row.id)}`)
      }}
    />
  )
}

export function ObjectNewRoute() {
  const { app = '', object = '' } = useParams()
  const navigate = useNavigate()
  const objectPath = useObjectPath(app)
  const [search] = useSearchParams()
  const prefill = prefillFromSearch(search)
  // 页头（"新建客户" + 面包屑）由 ObjectFormPage 渲染在表单卡片之外（ADR-138）
  return (
    <ObjectFormPage
      key={`${app}/${object}/new`}
      app={app}
      object={object}
      listHref={objectPath(object)}
      {...(prefill ? { prefill } : {})}
      onDone={(id) => navigate(id ? `${objectPath(object)}/${enc(id)}` : objectPath(object), { replace: true })}
      onCancel={() => navigate(-1)}
    />
  )
}

export function ObjectEditRoute() {
  const { app = '', object = '', id = '' } = useParams()
  const navigate = useNavigate()
  const objectPath = useObjectPath(app)
  const detail = `${objectPath(object)}/${enc(id)}`
  return (
    <ObjectFormPage
      key={`${app}/${object}/${id}/edit`}
      app={app}
      object={object}
      id={id}
      listHref={objectPath(object)}
      onDone={() => navigate(detail, { replace: true })}
      onCancel={() => navigate(detail)}
    />
  )
}

export function ObjectDetailRoute() {
  const { app = '', object = '', id = '' } = useParams()
  const navigate = useNavigate()
  const objectPath = useObjectPath(app)
  return (
    <ObjectDetailPage
      key={`${app}/${object}/${id}`}
      app={app}
      object={object}
      id={id}
      onEdit={() => navigate(`${objectPath(object)}/${enc(id)}/edit`)}
      onOpen={(o, rid) => navigate(`${objectPath(o)}/${enc(rid)}`)}
      onCreateRelated={(o, field, parentId) => navigate(relatedCreatePath(objectPath(o), field, parentId))}
      listHref={objectPath(object)}
      {...recordExtensions}
    />
  )
}
