import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ApiClient, UiPreferences } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { darkTokens } from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'
import { PREFERENCES_KEY } from './preferences.ts'
import { routerPath, ThemedRoot } from './ThemedRoot.tsx'
import { renderHtml } from './testing.tsx'

// 个人偏好的主题真正生效（ADR-129）：dark 用暗色 token，system 跟随系统，缺省浅色。
async function render(prefs: UiPreferences, pathname = '/'): Promise<string> {
  const qc = new QueryClient()
  qc.setQueryData(PREFERENCES_KEY, prefs)
  const path = { get: () => pathname, subscribe: () => () => {} }
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={{} as ApiClient}>
        <ThemedRoot path={path}>
          <span>内容</span>
        </ThemedRoot>
      </RendererProvider>
    </QueryClientProvider>,
  )
}

describe('ThemedRoot 主题偏好', () => {
  it('theme=dark 注入暗色变量', async () => {
    const html = await render({ theme: 'dark' })
    expect(html).toContain('data-zk-scheme="dark"')
    expect(html).toContain(`--zk-color-bg-layout:${darkTokens.color.bgLayout};`)
  })
  it('theme=light 与未设置为浅色', async () => {
    expect(await render({ theme: 'light' })).toContain('data-zk-scheme="light"')
    expect(await render({})).toContain('data-zk-scheme="light"')
  })
})

// 登录后经前端路由跳转（不刷新）也要读取个人偏好：ThemedRoot 在路由之外，路径变化经 routerPath 订阅（ADR-480）
describe('ThemedRoot 随路由切换重新判断登录页', () => {
  it('登录页不读个人偏好（浅色），离开登录页后用偏好的暗色', async () => {
    expect(await render({ theme: 'dark' }, '/login')).toContain('data-zk-scheme="light"')
    expect(await render({ theme: 'dark' }, '/')).toContain('data-zk-scheme="dark"')
  })
  it('routerPath 在路由导航后返回新路径并通知订阅者', () => {
    let listener: ((s: { location: { pathname: string } }) => void) | undefined
    const router = {
      state: { location: { pathname: '/login' } },
      subscribe(fn: (s: { location: { pathname: string } }) => void) {
        listener = fn
        return () => {
          listener = undefined
        }
      },
    }
    const path = routerPath(router)
    expect(path.get()).toBe('/login')
    let notified = 0
    const off = path.subscribe(() => notified++)
    router.state = { location: { pathname: '/' } }
    listener?.(router.state)
    expect(path.get()).toBe('/')
    expect(notified).toBe(1)
    off()
    expect(listener).toBeUndefined()
  })
})
