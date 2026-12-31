import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, WECHAT_KEY } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MePage } from './MePage.tsx'

// "我的" 页（ADR-145）：头像卡片（姓名、账号、主部门与职务）→ 个人设置 → 外观与桌面版 → 退出登录（最下方）。
const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

describe('MePage', () => {
  it('头像卡片显示姓名首字、账号与部门职务；分组顺序为 资料 → 设置 → 其他 → 退出', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.user.me'], {
      id: 'u1',
      username: 'zhangsan',
      displayName: '张三',
      departments: [
        { id: 'd2', name: '华东销售部', isPrimary: false, title: null },
        { id: 'd1', name: '总部', isPrimary: true, title: '经理' },
      ],
      platformRoles: ['platform_admin'],
    })
    qc.setQueryData(['platform.ui.preferences.get'], { theme: 'system' })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <MePage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('data-zk="me-profile"')
    expect(html).toMatch(/data-zk="me-avatar"[^>]*>张</)
    expect(html).toContain('zhangsan')
    // 主部门在前，带职务
    expect(html.indexOf('总部')).toBeLessThan(html.indexOf('华东销售部'))
    expect(html).toContain('经理')
    expect(html).toContain('平台管理员')
    // 外观显示当前取值
    expect(html).toContain('跟随系统')
    const order = ['data-zk="me-profile"', 'data-zk="me-settings"', 'data-zk="me-more"', 'data-action="logout"'].map(
      (k) => html.indexOf(k),
    )
    expect(order.every((p) => p >= 0)).toBe(true)
    expect(order).toEqual([...order].sort((a, b) => a - b))
    // 不再有 "当前用户" 这样的分组标题
    expect(html).not.toContain('当前用户')
  })
  it('不再单独显示 "微信"：微信在 "连接器" 里，与桌面一致（ADR-424）', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.user.me'], { id: 'u1', username: 'zhangsan', displayName: '张三', platformRoles: [] })
    qc.setQueryData(['platform.ui.preferences.get'], {})
    qc.setQueryData(WECHAT_KEY, { available: true, binding: { status: 'active', notify: true } })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <MePage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).not.toContain('data-zk="m-me-wechat"')
    expect(html).not.toContain('已绑定')
  })
  it('外观：背景显示本人选择（没选时为全站默认）与减少透明度开关（ADR-439）', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['platform.user.me'], { id: 'u1', username: 'zhangsan', displayName: '张三', platformRoles: [] })
    qc.setQueryData(['platform.ui.preferences.get'], { appearance: { reduceTransparency: true } })
    qc.setQueryData(['platform.ui.appearance.default'], { background: 'builtin:ridge', blur: 0, dim: 0 })
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <MePage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('data-action="background"')
    expect(html).toContain('远山')
    // 没有上传过图片：提示在电脑上上传
    expect(html).toContain('在电脑上')
    expect(html).toMatch(
      /data-zk="reduce-transparency"[^>]*aria-checked="true"|aria-checked="true"[^>]*data-zk="reduce-transparency"/,
    )
  })
  it('外观 v3：默认实底只显示沉浸玻璃开关；开启后才显示背景与减少透明度（ADR-553）', async () => {
    const render = async (appearance: Record<string, unknown>) => {
      const qc = new QueryClient()
      qc.setQueryData(['platform.user.me'], { id: 'u1', username: 'zhangsan', displayName: '张三', platformRoles: [] })
      qc.setQueryData(['platform.ui.preferences.get'], { appearance })
      return renderHtml(
        <QueryClientProvider client={qc}>
          <RendererProvider client={never}>
            <MePage />
          </RendererProvider>
        </QueryClientProvider>,
      )
    }
    const solid = await render({})
    expect(solid).toContain('data-zk="immersive"')
    expect(solid).not.toContain('data-action="background"')
    expect(solid).not.toContain('data-zk="reduce-transparency"')
    const immersive = await render({ immersive: true })
    expect(immersive).toContain('data-action="background"')
    expect(immersive).toContain('data-zk="reduce-transparency"')
  })
})
