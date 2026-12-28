import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError, createApiClient } from '@zeokeel/api-client'
import { PERMISSIONS_QUERY_KEY, RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { BROWSER_OVERVIEW_QUERY_KEY, type BrowserOverview } from '../../shared/browserDevices.ts'
import { renderHtml } from '../../shared/testing.tsx'
import { permsForRoles } from '../../test-fixtures/permissions.fixtures.ts'
import { BrowserPolicyPage } from './BrowserPolicyPage.tsx'
import { type BrowserPolicy, POLICY_QUERY_KEY } from './browserPolicy.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const me = (roles: string[] = ['platform_admin']) => ({
  id: 'me-1',
  username: 'admin',
  displayName: '管理员',
  email: null,
  phone: null,
  status: 'active',
  locale: 'zh-CN',
  timezone: 'Asia/Shanghai',
  managerId: null,
  isService: false,
  departments: [],
  createdAt: '',
  updatedAt: '',
  lastLoginAt: null,
  platformRoles: roles,
})

const policy = (over: Partial<BrowserPolicy> = {}): BrowserPolicy => ({
  siteBlocklist: ['*.gov.cn', '*.icbc.com.cn'],
  hardForbidden: ['chrome://', 'file://'],
  isDefault: true,
  defaultSiteBlocklist: ['*.gov.cn', '*.icbc.com.cn'],
  ...over,
})

async function renderPage(
  opts: {
    policy?: BrowserPolicy
    error?: unknown
    roles?: string[]
    meError?: unknown
    /** 不写入 me 缓存（身份未确认/加载中）。 */
    mePending?: boolean
    lng?: string
    overview?: Partial<BrowserOverview>
  } = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  if (opts.meError !== undefined) {
    for (const queryKey of [['platform.user.me'], PERMISSIONS_QUERY_KEY]) {
      await qc.prefetchQuery({
        queryKey,
        queryFn: async () => {
          throw opts.meError
        },
        retry: false,
      })
    }
  } else if (!opts.mePending) {
    qc.setQueryData(['platform.user.me'], me(opts.roles))
    qc.setQueryData(PERMISSIONS_QUERY_KEY, permsForRoles(opts.roles ?? ['platform_admin']))
  }
  qc.setQueryData(BROWSER_OVERVIEW_QUERY_KEY, {
    enabled: true,
    available: true,
    summary: { users: 1, devices: 2, online: 1 },
    items: [
      {
        deviceId: 'd1',
        userId: 'u1',
        userName: '张三',
        name: 'Windows',
        browser: 'chrome',
        online: true,
        createdAt: '2026-12-01T00:00:00Z',
      },
      {
        deviceId: 'd2',
        userId: 'u1',
        userName: '张三',
        name: 'macOS',
        browser: 'edge',
        online: false,
        lastSeenAt: '2026-12-14T00:00:00Z',
        createdAt: '2026-12-01T00:00:00Z',
      },
    ],
    ...opts.overview,
  })
  if (opts.error === undefined) qc.setQueryData(POLICY_QUERY_KEY, opts.policy ?? policy())
  else
    await qc.prefetchQuery({
      queryKey: POLICY_QUERY_KEY,
      queryFn: async () => {
        throw opts.error
      },
      retry: false,
    })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <BrowserPolicyPage />
      </RendererProvider>
    </QueryClientProvider>,
    opts.lng ?? 'zh-CN',
  )
}

const buttonTag = (html: string, action: string) =>
  new RegExp(`<button[^>]*data-action="${action}"[^>]*>`).exec(html)?.[0] ?? ''

describe('浏览器插件不可用的原因（ADR-550）', () => {
  it('概况 available=false 时显示服务端给出的原因', async () => {
    const html = await renderPage({ overview: { available: false, reason: '站点地址是 http' } })
    expect(html).toContain('data-zk="browser-unavailable"')
    expect(html).toContain('浏览器插件暂不能连接：站点地址是 http')
  })
})

describe('/admin/browser：浏览器连接总开关与全员概况（ADR-194）', () => {
  it('显示总开关、汇总、员工设备与审计入口（不含浏览内容）', async () => {
    const html = await renderPage({ roles: ['platform_admin'] })
    expect(html).toContain('data-zk="browser-admin-overview"')
    expect(html).toContain('data-action="browser-enabled-switch"')
    expect(html).toContain('已开启')
    expect(html).toContain('已连接员工')
    expect(html).toContain('张三')
    expect(html).toContain('Chrome · Windows')
    expect(html).toContain('Edge · macOS')
    expect(html).toContain('href="/admin/audit?capabilityId=platform.browser.evaluate"')
  })

  it('关闭状态：说明影响', async () => {
    const html = await renderPage({ roles: ['platform_admin'], overview: { enabled: false } })
    expect(html).toContain('已关闭')
    expect(html).toContain('所有插件连接已断开')
  })
})

describe('/admin/browser：浏览器插件（总开关、连接概况、站点黑名单 platform.browser.policy.*）', () => {
  it('默认名单：显示当前名单、硬禁止项与授权/推送说明；没有改动时保存按钮不可用', async () => {
    const html = await renderPage()
    expect(html).toContain('浏览器插件')
    expect(html).toContain('默认名单')
    expect(html).toContain('已填写 2 条')
    expect(html).toContain('*.gov.cn')
    expect(html).toContain('*.icbc.com.cn')
    // 硬禁止项只读展示
    expect(html).toContain('硬禁止项（只读）')
    expect(html).toContain('chrome://')
    expect(html).toContain('file://')
    expect(html).toContain('不可配置或放宽')
    // 说明：一次授权、断开即失效、修改会推送到已连接会话、Chrome Infobar 正常
    expect(html).toContain('一次授权仅对当前会话有效')
    expect(html).toContain('断开连接、停止会话或服务重启即失效')
    expect(html).toContain('推送失败的会话会被断开')
    expect(html).toContain('正在调试此浏览器')
    // 页头唯一主按钮是保存（当前未改动，disabled）；恢复默认是次要按钮
    expect(html).toContain('data-action="save-blocklist"')
    expect(buttonTag(html, 'save-blocklist')).toContain('ant-btn-primary')
    expect(buttonTag(html, 'save-blocklist')).toContain('disabled')
    expect(html).toContain('data-action="restore-default"')
    expect(html).not.toContain('有未保存的修改')
  })

  it('自定义空名单：提示仅硬禁止项生效；没有改动时保存不可用，仍可恢复默认', async () => {
    const html = await renderPage({ policy: policy({ siteBlocklist: [], isDefault: false }) })
    expect(html).toContain('自定义名单')
    expect(html).toContain('已填写 0 条')
    expect(html).toContain('当前没有自定义黑名单条目')
    expect(html).toContain('chrome://')
    expect(buttonTag(html, 'save-blocklist')).toContain('disabled')
    expect(buttonTag(html, 'restore-default')).not.toContain('disabled')
  })

  it('读取失败：显示 ErrorState 与重试，不显示编辑表单', async () => {
    const html = await renderPage({
      error: new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true }),
    })
    expect(html).toContain('data-state="error"')
    expect(html).toContain('data-action="retry"')
    expect(html).not.toContain('data-action="save-blocklist"')
  })

  it('加载中：显示骨架屏', async () => {
    const qc = new QueryClient()
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <BrowserPolicyPage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('ant-skeleton')
    expect(html).toContain('浏览器插件')
    expect(html).toContain('data-state="loading"')
    // 身份未确认时不渲染编辑/保存/恢复内容
    expect(html).not.toContain('data-action="save-blocklist"')
    expect(html).not.toContain('data-action="restore-default"')
    expect(html).not.toContain('data-zk="browser-policy-editor"')
  })

  it('英文文案：标题、硬禁止与保存/恢复按钮', async () => {
    const html = await renderPage({ lng: 'en-US' })
    expect(html).toContain('Browser extension')
    expect(html).toContain('Hard-forbidden')
    expect(html).toContain('Save blocklist')
    expect(html).toContain('Restore defaults')
    expect(html).not.toContain('浏览器插件')
  })
  it('非 platform_admin 直访（auditor / org_admin / app_creator / 普通用户）：无权限态 + 返回工作台，不渲染策略编辑/保存/恢复内容', async () => {
    for (const roles of [['auditor'], ['org_admin'], ['app_creator'], []]) {
      const html = await renderPage({ roles, policy: policy() })
      expect(html).toContain('data-zk="browser-no-access"')
      expect(html).toContain('data-state="forbidden"')
      expect(html).toContain('无权访问该页面')
      expect(html).toContain('浏览器站点黑名单仅平台管理员可查看与编辑')
      expect(html).toContain('data-action="no-access-home"')
      expect(html).toContain('href="/"')
      // 不渲染管理内容：编辑表单、保存、恢复默认、硬禁止/说明/策略编辑器
      expect(html).not.toContain('data-zk="browser-policy-editor"')
      expect(html).not.toContain('data-action="save-blocklist"')
      expect(html).not.toContain('data-action="restore-default"')
      expect(html).not.toContain('data-zk="browser-hard-forbidden"')
      expect(html).not.toContain('data-zk="browser-policy-safety"')
      expect(html).not.toContain('data-zk="policy-kind"')
      // 仅「返回工作台」一个主按钮
      expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
    }
  })

  it('身份读取失败：ErrorState + 重试，不误报为无权限或策略内容', async () => {
    const html = await renderPage({
      meError: new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true }),
    })
    expect(html).toContain('data-zk="browser-policy-page"')
    expect(html).toContain('data-state="error"')
    expect(html).toContain('data-action="retry"')
    expect(html).not.toContain('data-zk="browser-no-access"')
    expect(html).not.toContain('data-action="save-blocklist"')
  })

  it('身份未确认（显式）：加载骨架屏 + 页头；不渲染无权限或策略内容', async () => {
    const html = await renderPage({ mePending: true })
    expect(html).toContain('data-state="loading"')
    expect(html).toContain('ant-skeleton')
    expect(html).not.toContain('data-zk="browser-no-access"')
    expect(html).not.toContain('data-action="save-blocklist"')
  })

  it('企业统一部署卡片：按 policy.get 的 deploy 展示扩展 ID 与策略片段下载（ADR-475）', async () => {
    const html = await renderPage({
      policy: policy({
        deploy: {
          available: true,
          extensionId: 'abcdefghijklmnopabcdefghijklmnop',
          version: '0.4.0',
          updateUrl: 'https://paas.example.com/browser/ext/update.xml',
          crxUrl: 'https://paas.example.com/browser/ext/zeokeel-browser-0.4.0.crx',
          platformUrl: 'https://paas.example.com',
        },
      }),
    })
    expect(html).toContain('data-zk="browser-deploy"')
    expect(html).toContain('abcdefghijklmnopabcdefghijklmnop')
    expect(html).toContain('data-action="download-chromeReg"')
  })
})
