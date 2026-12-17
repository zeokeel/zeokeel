import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { CrashView, newDiagnosticId } from '@zeokeel/ui'
import { useEffect, useState } from 'react'
import { type RouteObject, useLocation, useNavigate, useRouteError } from 'react-router'

/**
 * 移动端路由级错误页（第 12.10.6 节、ADR-260）：与桌面同一 CrashView（业务化文案、诊断编号、重试 / 返回 / 复制），
 * 替代 React Router 默认的英文错误页；底部标签栏内的页面出错时标签栏保留。
 */
export function MobileRouteError() {
  const error = useRouteError()
  const { t } = useTranslation()
  const navigate = useNavigate()
  const location = useLocation()
  const qc = useQueryClient()
  const [id] = useState(() => newDiagnosticId())
  useEffect(() => {
    console.error(`[${id}] 页面渲染异常`, error)
  }, [id, error])
  const back = typeof window !== 'undefined' && window.history.length > 1
  return (
    <div className="m-page" data-zk="m-route-error">
      <main className="m-body">
        <CrashView
          error={error}
          id={id}
          onRetry={() => {
            // 出错页面的查询此时已无人使用：丢弃这些缓存，重试时重新读取，而不是用同一份数据再出错一次
            qc.removeQueries({ type: 'inactive' })
            void navigate(location.pathname + location.search + location.hash, { replace: true })
          }}
          onBack={() => void (back ? navigate(-1) : navigate('/'))}
          backLabel={back ? t('crash.back') : t('crash.home')}
        />
      </main>
    </div>
  )
}

/** 给路由树中每一层没有错误边界的路由加上 MobileRouteError（不改动已有的）。 */
export function withRouteErrors(routes: readonly RouteObject[]): RouteObject[] {
  return routes.map((r) => {
    const children = r.children ? withRouteErrors(r.children) : undefined
    const out = { ...r, ...(children ? { children } : {}) } as RouteObject
    if (!r.ErrorBoundary && !r.errorElement) out.ErrorBoundary = MobileRouteError
    return out
  })
}
