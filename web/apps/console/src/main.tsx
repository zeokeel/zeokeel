import { QueryClientProvider } from '@tanstack/react-query'
import { I18nextProvider } from '@zeokeel/i18n'
import { RendererProvider } from '@zeokeel/renderer'
import { startPwa } from '@zeokeel/ui'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { createBrowserRouter, RouterProvider } from 'react-router'
import { apiClient } from './client.ts'
import { ConfirmDialog } from './confirm/ConfirmDialog.tsx'
import { PwaSlot } from './features/pwa/PwaSlot.tsx'
import { routeTable } from './routes.tsx'
import { createConsoleI18n } from './shared/i18n.ts'
import { createQueryClient } from './shared/queryClient.ts'
import { ThemedRoot } from './shared/ThemedRoot.tsx'
import { redirectToMobileIfNeeded } from './shell/mobileRedirect.ts'
import './global.css'

const queryClient = createQueryClient()
const router = createBrowserRouter(routeTable)

async function main(): Promise<void> {
  // 手机打开桌面地址：启动前就跳到 /m（B12，ADR-354），不先加载桌面页面再跳（避免加载中途跳转被当成版本更新）
  if (redirectToMobileIfNeeded(window.location)) return
  // 可安装应用（第 12.14 节）：记下浏览器的安装事件；Service Worker 在页面加载完、空闲后再注册
  startPwa('/sw.js', '/')
  const lng = navigator.language.startsWith('en') ? 'en-US' : 'zh-CN'
  const i18n = await createConsoleI18n(lng, { deferPageMessages: true })
  const root = document.getElementById('root')
  if (!root) throw new Error('缺少 #root')
  createRoot(root).render(
    <StrictMode>
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={queryClient}>
          <RendererProvider client={apiClient}>
            <ThemedRoot>
              <RouterProvider router={router} />
              <ConfirmDialog />
              <PwaSlot />
            </ThemedRoot>
          </RendererProvider>
        </QueryClientProvider>
      </I18nextProvider>
    </StrictMode>,
  )
}

void main()
