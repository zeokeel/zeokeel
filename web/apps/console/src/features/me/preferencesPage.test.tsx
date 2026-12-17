import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { PREFERENCES_KEY } from '../../shared/preferences.ts'
import { renderHtml } from '../../shared/testing.tsx'
import { PreferencesPage } from './PreferencesPage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

describe('/me/preferences 每页条数', () => {
  it('空输入框显示占位「默认 20」', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    qc.setQueryData(PREFERENCES_KEY, {})
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <PreferencesPage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('每页条数')
    expect(html).toContain('placeholder="默认 20"')
  })
})
