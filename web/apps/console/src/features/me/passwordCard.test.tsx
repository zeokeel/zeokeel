import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { PasswordCard } from './PasswordCard.tsx'

const render = (localPassword: boolean) => {
  const qc = new QueryClient()
  qc.setQueryData(['auth.session'], { userId: 'u', localPassword })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={createApiClient()}>
        <PasswordCard />
      </RendererProvider>
    </QueryClientProvider>,
  )
}

describe('安全设置 · 修改密码（ADR-120）', () => {
  it('有本地密码时显示三个密码框', async () => {
    const html = await render(true)
    expect(html).toContain('修改密码')
    expect(html.match(/type="password"/g)?.length).toBe(3)
  })
  it('单点登录账号不显示', async () => {
    expect(await render(false)).not.toContain('data-zk="password-card"')
  })
})
