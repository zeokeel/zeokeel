import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { CrashView, newDiagnosticId } from '@zeokeel/ui'
import { useEffect, useState } from 'react'
import { type RouteObject, useLocation, useNavigate, useRouteError } from 'react-router'

/** 是否有可以返回的上一页（直接打开深链时没有）。 */
function canGoBack(): boolean {
  return typeof window !== 'undefined' && window.history.length > 1
}

/**
 * 路由级错误页（第 12.10.6 节、ADR-260）：替代 React Router 默认的英文 "Unexpected Application Error"。
 * 挂在每一层路由上：页面出错时外壳（侧栏、顶栏）保留，只替换内容区。
 * 重试 = 丢弃出错页面的查询缓存并以同一地址重新导航（新的 location 让路由重新渲染该页面）；返回 = 上一页，没有历史时回首页。
 */
export function RouteErrorPage() {
  const error = useRouteError()
  const { t } = useTranslation()
  const navigate = useNavigate()
  const location = useLocation()
  const qc = useQueryClient()
  const [id] = useState(() => newDiagnosticId())
  useEffect(() => {
    console.error(`[${id}] 页面渲染异常`, error)
  }, [id, error])
  const back = canGoBack()
  return (
    <div className="zk-container">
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
    </div>
  )
}

/** 给路由树中每一层没有错误边界的路由加上 RouteErrorPage（不改动已有的）。 */
export function withRouteErrors(routes: readonly RouteObject[]): RouteObject[] {
  return routes.map((r) => {
    const children = r.children ? withRouteErrors(r.children) : undefined
    const out = { ...r, ...(children ? { children } : {}) } as RouteObject
    if (!r.ErrorBoundary && !r.errorElement) out.ErrorBoundary = RouteErrorPage
    return out
  })
}
