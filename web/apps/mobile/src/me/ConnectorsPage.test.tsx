import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, WECHAT_KEY } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { AUTH_POPUP_BODY_STYLE, MOBILE_CONNECTORS_KEY, MobileConnectorsPage } from './ConnectorsPage.tsx'

const card = (o: Record<string, unknown> = {}) => ({
  name: 'demo',
  title: '演示连接器',
  vendor: '演示',
  description: '',
  version: '1.0.0',
  iconData: '',
  abilities: ['消息', '日历'],
  status: 'available',
  statusText: '可用',
  hint: '通过公司演示应用',
  action: 'detail',
  mode: 'org',
  modeText: '',
  authOptions: [],
  enabled: true,
  ...o,
})

async function render(
  data: unknown,
  wechat: unknown = { available: true, binding: { status: 'active', notify: true } },
) {
  const qc = new QueryClient()
  qc.setQueryData(MOBILE_CONNECTORS_KEY, data)
  qc.setQueryData(WECHAT_KEY, wechat)
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
        <MobileConnectorsPage />
      </RendererProvider>
    </QueryClientProvider>,
  )
}

// 手机端 "连接器"（第 23.5.7.1 节，ADR-386）：看状态、开关、完成授权；微信绑定状态；自定义连接入口
describe('MobileConnectorsPage', () => {
  it('三组：微信、连接器（状态、开关、授权按钮）、自定义连接入口', async () => {
    const html = await render({
      customAllowed: true,
      items: [
        card(),
        card({
          name: 'b',
          title: '钉钉',
          status: 'not_connected',
          statusText: '未连接',
          hint: '需要你用钉钉账号授权一次',
          action: 'authorize',
        }),
        card({ name: 'c', title: '企业微信', status: 'expired', statusText: '需要重新授权', action: 'reauthorize' }),
        card({ name: 'd', title: '飞书', status: 'not_enabled', statusText: '管理员还没有开通', action: 'none' }),
      ],
    })
    expect(html).toContain('data-zk="m-connectors"')
    expect(html).toContain('data-zk="m-connectors-wechat"')
    expect(html).toContain('已绑定')
    expect((html.match(/data-zk="m-connector-row"/g) ?? []).length).toBe(4)
    expect((html.match(/data-action="m-connector-toggle"/g) ?? []).length).toBe(1)
    expect(html).toContain('data-action="m-connector-authorize"')
    expect(html).toContain('data-action="m-connector-reauthorize"')
    expect(html).toContain('需要你用钉钉账号授权一次')
    expect(html).toContain('管理员还没有开通')
    expect(html).toContain('data-action="m-connectors-custom"')
    expect(html).not.toMatch(/token|OAuth|CLI/i)
  })
  it('没有可用连接器：说明', async () => {
    const html = await render({ customAllowed: false, items: [] })
    expect(html).toContain('公司还没有开通可用的连接器')
    expect(html).not.toContain('data-action="m-connectors-custom"')
  })
})

// 授权弹层在 375 宽下按钮右侧顶到屏幕边（r7 走查）：弹层主体的内边距要算进宽度里。
describe('授权弹层样式', () => {
  it('内边距不撑出屏幕', () => {
    expect(AUTH_POPUP_BODY_STYLE.boxSizing).toBe('border-box')
  })
})
