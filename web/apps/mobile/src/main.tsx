import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { shouldRetryQuery } from '@zeokeel/api-client'
import { I18nextProvider } from '@zeokeel/i18n'
import { RendererProvider } from '@zeokeel/renderer'
import { startPwa } from '@zeokeel/ui'
import { ConfigProvider, unstableSetRender } from 'antd-mobile'
import enUS from 'antd-mobile/es/locales/en-US'
import zhCN from 'antd-mobile/es/locales/zh-CN'
import { StrictMode, useSyncExternalStore } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { createBrowserRouter, RouterProvider } from 'react-router'
import { apiClient } from './client.ts'
import { ConfirmPopup } from './confirm/ConfirmPopup.tsx'
import { BASENAME, entryRedirect, expiredLoginPath } from './paths.ts'
import { PUBLIC_BASENAME, publicRouteOf } from './public/model.ts'
import { publicRouteTable } from './public/routes.tsx'
import { createMobileI18n } from './pwa/i18n.ts'
import { PwaSlot } from './pwa/PwaSlot.tsx'
import { routeTable } from './routes.tsx'
import { isUnauthenticated } from './session.ts'
import { MobileTheme } from './theme.tsx'
import './styles.css'

// antd-mobile 5 的 Toast / Dialog 等命令式 API 在 React 19 下需要指定渲染函数
unstableSetRender((node, container) => {
  const el = container as Element & { _root?: Root }
  el._root ??= createRoot(container)
  el._root.render(node)
  return async () => {
    await Promise.resolve()
    el._root?.unmount()
    delete el._root
  }
})

// 公开表单页 /p/*（第 12.13 节）：独立的路由，不加载会话、不显示确认弹层
const isPublic = publicRouteOf(window.location.pathname)
// 可安装应用（第 12.14 节，作用域 /m/）：公开表单页不提供安装
if (!isPublic) startPwa('/m/sw.js', '/m/')
const redirect = isPublic ? undefined : entryRedirect(window.location.pathname, window.location.search)
if (redirect) window.history.replaceState(null, '', redirect)

const router = isPublic
  ? createBrowserRouter(publicRouteTable, { basename: PUBLIC_BASENAME })
  : createBrowserRouter(routeTable, { basename: BASENAME })

// 会话过期（401）：转到登录页，登录后回到当前页面
const onError = (e: unknown) => {
  if (isPublic || !isUnauthenticated(e)) return
  const here = router.state.location
  const to = expiredLoginPath(here.pathname, here.search)
  if (to) void router.navigate(to, { replace: true })
}
const queryClient = new QueryClient({
  queryCache: new QueryCache({ onError }),
  mutationCache: new MutationCache({ onError }),
  defaultOptions: {
    queries: { staleTime: 30_000, refetchOnWindowFocus: false, retry: shouldRetryQuery },
  },
})

/** 当前路由路径（主题根组件在 RouterProvider 之外，订阅 router 状态）。 */
function useRouterPath(): string {
  return useSyncExternalStore(router.subscribe, () => router.state.location.pathname)
}

/** 明暗跟随个人偏好（ADR-147）；登录页与公开表单页不读偏好，固定浅色。 */
function ThemedApp() {
  const path = useRouterPath()
  return (
    <MobileTheme enabled={!isPublic && path !== '/login'}>
      <RouterProvider router={router} />
      {!isPublic && <ConfirmPopup />}
      {!isPublic && <PwaSlot />}
    </MobileTheme>
  )
}

async function main(): Promise<void> {
  const lng = navigator.language.startsWith('en') ? 'en-US' : 'zh-CN'
  const i18n = await createMobileI18n(lng)
  document.documentElement.lang = lng
  const root = document.getElementById('root')
  if (!root) throw new Error('缺少 #root')
  createRoot(root).render(
    <StrictMode>
      <I18nextProvider i18n={i18n}>
        <ConfigProvider locale={lng === 'en-US' ? enUS : zhCN}>
          <QueryClientProvider client={queryClient}>
            <RendererProvider client={apiClient}>
              {/* 设计 token 的 CSS 变量（--zk-*）与 antd-mobile 主题变量（--adm-*，同源，ADR-127）由 MobileTheme 注入；站点页面由 SiteLayout 以品牌主色覆盖 */}
              <ThemedApp />
            </RendererProvider>
          </QueryClientProvider>
        </ConfigProvider>
      </I18nextProvider>
    </StrictMode>,
  )
}

void main()
