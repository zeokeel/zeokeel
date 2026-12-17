import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ApiClient, UiPreferences } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { darkTokens } from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'
import { PREFERENCES_KEY } from './preferences.ts'
import { ThemedRoot } from './ThemedRoot.tsx'
import { renderHtml } from './testing.tsx'

// 个人偏好的主题真正生效（ADR-129）：dark 用暗色 token，system 跟随系统，缺省浅色。
async function render(prefs: UiPreferences): Promise<string> {
  const qc = new QueryClient()
  qc.setQueryData(PREFERENCES_KEY, prefs)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={{} as ApiClient}>
        <ThemedRoot>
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
