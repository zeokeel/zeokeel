import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { SettingsPage } from './SettingsPage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

describe('站点设置页（走查 G6）', () => {
  it('不出现内部键名；未设置时显示默认值；没有通知渠道时不显示 "保存"', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.settings.get'], { settings: {} })
    qc.setQueryData(['platform.settings.get', 'notify.channels'], { settings: {} })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <SettingsPage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).not.toContain('assistant.*')
    expect(html).toContain('默认：8 小时')
    expect(html).toContain('默认：每人每天 100,000 行')
    expect(html).not.toContain('未设置（使用默认值）')
    expect(html).not.toContain('data-action="save-channels"')
    // 整行可点编辑（ADR-140）：不再每行一个 "编辑" 文字按钮，行尾只有一个带名称的箭头
    expect(html).not.toMatch(/>编\s?辑</)
    expect(html).toContain('aria-label="编辑 会话闲置超时"')
    expect(html).toMatch(/<tr[^>]*data-row-key="security.session_idle_timeout"[^>]*>/)
    expect(/<tr[^>]*data-row-key="security.session_idle_timeout"[^>]*>/.exec(html)?.[0]).toContain('cursor:pointer')
  })

  it('顶部横幅统一指向「模型与计费」（中英文），不再出现旧的 "前往 AI 模型"', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.settings.get'], { settings: {} })
    qc.setQueryData(['platform.settings.get', 'notify.channels'], { settings: {} })
    const node = (
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <SettingsPage />
        </RendererProvider>
      </QueryClientProvider>
    )
    const zh = await renderHtml(node)
    expect(zh).toContain('模型接入、计费与用量在「模型与计费」中设置。')
    expect(zh).toContain('前往模型与计费')
    expect(zh).not.toContain('前往 AI 模型')
    const en = await renderHtml(node, 'en-US')
    expect(en).toContain('Models &amp; billing')
    expect(en).not.toContain('Go to AI model')
  })
})
