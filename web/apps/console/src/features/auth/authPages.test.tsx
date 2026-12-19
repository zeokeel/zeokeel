import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { Route, Routes } from 'react-router'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ConfirmPage } from './ConfirmPage.tsx'
import { ConsentPage } from './ConsentPage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

async function render(path: string): Promise<string> {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <Routes>
          <Route path="/confirm/:id" element={<ConfirmPage />} />
          <Route path="/consent/:id" element={<ConsentPage />} />
        </Routes>
      </RendererProvider>
    </QueryClientProvider>,
    'zh-CN',
    path,
  )
}

describe('确认页与授权页使用同一套玻璃场景（跟随明暗）', () => {
  for (const [path, title] of [
    ['/confirm/c1', '确认操作'],
    ['/consent/c1', '授权'],
  ] as const) {
    it(path, async () => {
      const html = await render(path)
      expect(html).toContain('data-scheme="follow"')
      expect(html.match(/<main\b/g)).toHaveLength(1)
      expect(html).toMatch(/<section[^>]*class="[^"]*zk-auth-card"[^>]*aria-labelledby="[^"]+"/)
      expect(html).toMatch(new RegExp(`<h1[^>]*>[^<]*${title}`))
    })
  }
})
