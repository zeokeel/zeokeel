import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MeSettingsList, MobileNotificationSettingsPage, MobilePasswordPage } from './pages.tsx'

const wrap = (qc: QueryClient, node: React.ReactNode) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient()}>{node}</RendererProvider>
  </QueryClientProvider>
)

describe('移动端个人设置页（ADR-121）', () => {
  it('"我的" 页入口：有委托权限且有本地密码时三项都在', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['capabilities', ''], new Set(['platform.delegate.set']))
    qc.setQueryData(['auth.session'], { userId: 'u', localPassword: true })
    const html = await renderHtml(wrap(qc, <MeSettingsList />))
    expect(html).toContain('审批委托')
    expect(html).toContain('通知设置')
    expect(html).toContain('修改密码')
  })

  it('单点登录账号不显示修改密码', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['capabilities', ''], new Set<string>())
    qc.setQueryData(['auth.session'], { userId: 'u', localPassword: false })
    const html = await renderHtml(wrap(qc, <MeSettingsList />))
    expect(html).not.toContain('修改密码')
    expect(html).not.toContain('审批委托')
  })

  it('修改密码页：三个密码框与说明', async () => {
    const html = await renderHtml(wrap(new QueryClient(), <MobilePasswordPage />), 'en-US')
    expect(html).toContain('Current password')
    expect(html).toContain('Repeat new password')
    expect(html.match(/type="password"/g)?.length).toBe(3)
  })

  it('通知设置：每类通知两个渠道开关', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.notification.preferences'], {
      items: [
        { kind: 'approval', channels: ['email'], custom: true },
        { kind: 'system', channels: [], custom: false },
      ],
    })
    const html = await renderHtml(wrap(qc, <MobileNotificationSettingsPage />))
    expect(html).toContain('审批')
    expect(html).toContain('IM 工作通知')
    expect(html.match(/role="switch"/g)?.length).toBe(4)
  })
})
