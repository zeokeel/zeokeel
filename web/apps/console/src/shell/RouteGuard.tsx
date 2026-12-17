import { useTranslation } from '@zeokeel/i18n'
import { usePermissionSet } from '@zeokeel/renderer'
import { EmptyState } from '@zeokeel/ui'
import { Button, Skeleton, Typography } from 'antd'
import type { ComponentType, ReactNode } from 'react'
import { Link, type RouteObject, useParams } from 'react-router'
import { requiresState } from '../features/nav.ts'
import type { FeatureRouteHandle, NavRequires } from '../features/types.ts'
import { useCapabilities } from '../features/useNav.ts'

const listOf = (v: string | readonly string[] | undefined): readonly string[] =>
  v === undefined ? [] : typeof v === 'string' ? [v] : v

/** 应用内页面（构建工作室等）：说明与联系人指向该应用的负责人。 */
function isAppScoped(req: NavRequires): boolean {
  return req.appAbility !== undefined || listOf(req.capability).some((c) => c.includes('{app}'))
}

/** 业务化的 "无权访问" 页（第 12.11.5 节）：这里是什么、通常由谁使用、该找谁。 */
export function AccessDenied({ about, app }: { about?: string | undefined; app: boolean }) {
  const { t } = useTranslation()
  return (
    <div data-zk="access-denied" data-state="forbidden" role="alert">
      <EmptyState
        size="large"
        illustration="search"
        title={t('accessDenied.title')}
        description={
          <>
            <div>{t(about ?? (app ? 'accessDenied.app' : 'accessDenied.platform'))}</div>
            <Typography.Text type="secondary">
              {t(app ? 'accessDenied.contactApp' : 'accessDenied.contactPlatform')}
            </Typography.Text>
          </>
        }
        action={
          <Link to="/" tabIndex={-1}>
            <Button type="primary" data-action="access-denied-home">
              {t('accessDenied.backHome')}
            </Button>
          </Link>
        }
      />
    </div>
  )
}

/**
 * 路由守卫（第 12.11.5 节，ADR-232）：与导航共用 requiresState。权限集 / 能力集加载中显示骨架；
 * 不满足时显示 "无权访问"，**不挂载页面组件**，因此该页的管理类请求不会发出。
 */
export function RouteGuard({
  requires,
  about,
  children,
}: {
  requires: NavRequires
  about?: string | undefined
  children: ReactNode
}) {
  const { app = '' } = useParams()
  const appScoped = isAppScoped(requires)
  const perms = usePermissionSet()
  const caps = useCapabilities(listOf(requires.capability).some((c) => c.includes('{app}')) ? app : '')
  const state = requiresState(requires, { app, ...(perms ? { perms } : {}), ...(caps ? { caps } : {}) })
  if (state === 'loading')
    return (
      <div data-zk="access-pending" aria-busy="true">
        <Skeleton active paragraph={{ rows: 6 }} />
      </div>
    )
  if (state === 'denied') return <AccessDenied about={about} app={appScoped} />
  return <>{children}</>
}

function guarded(Page: ComponentType, requires: NavRequires, about: string | undefined): ComponentType {
  function Guarded() {
    return (
      <RouteGuard requires={requires} about={about}>
        <Page />
      </RouteGuard>
    )
  }
  Guarded.displayName = `Guarded(${Page.displayName ?? Page.name ?? 'Page'})`
  return Guarded
}

/** 路由表中声明了 handle.requires 的页面经 RouteGuard 挂载（lazy 与 Component 路由、子路由一并处理）。 */
export function guardRoute(r: RouteObject): RouteObject {
  const h = r.handle as FeatureRouteHandle | undefined
  const children = r.children?.map(guardRoute)
  const changedChildren = children?.some((c, i) => c !== r.children?.[i])
  if (!h?.requires) return changedChildren ? ({ ...r, children } as RouteObject) : r
  const req = h.requires
  const out: RouteObject = { ...r, ...(children ? { children } : {}) } as RouteObject
  if (typeof r.lazy === 'function') {
    const load = r.lazy
    out.lazy = async () => {
      const m = await load()
      return m.Component ? { ...m, Component: guarded(m.Component, req, h.about) } : m
    }
  }
  if (r.Component) out.Component = guarded(r.Component, req, h.about)
  return out
}
