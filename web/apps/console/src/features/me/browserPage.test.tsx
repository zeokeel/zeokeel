import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError, createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { type BrowserPolicy, POLICY_QUERY_KEY } from '../platform-admin/browserPolicy.ts'
import { PairingPanel } from './BrowserConnectCard.tsx'
import { ActivityList, BrowserPage, BrowserPolicyReadonly, PendingCard } from './BrowserPage.tsx'
import {
  ACTIVITY_QUERY_KEY,
  type BrowserActivityItem,
  type BrowserConfirmation,
  CONFIRMATIONS_QUERY_KEY,
} from './browserActivity.ts'
import { type BrowserDeviceList, DEVICE_LIST_QUERY_KEY } from './browserDevices.ts'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const NOW = Date.parse('2026-12-15T00:00:00Z')
const iso = (offsetSec: number) => new Date(NOW + offsetSec * 1000).toISOString()

const policy = (over: Partial<BrowserPolicy> = {}): BrowserPolicy => ({
  siteBlocklist: ['*.gov.cn', '*.icbc.com.cn'],
  hardForbidden: ['chrome://', 'file://'],
  isDefault: true,
  defaultSiteBlocklist: ['*.gov.cn', '*.icbc.com.cn'],
  ...over,
})

const pending = (over: Partial<BrowserConfirmation> = {}): BrowserConfirmation => ({
  id: 'bconf_1',
  kind: 'domain_grant',
  sessionId: 'sess-1',
  origin: 'https://example.com',
  url: 'https://example.com/page',
  script: "const x = '<b>hi</b>'",
  scriptSha256: 'sha-1',
  createdAt: iso(-10),
  expiresAt: iso(30),
  ...over,
})

const activity = (over: Partial<BrowserActivityItem> = {}): BrowserActivityItem => ({
  at: '2026-12-15T00:00:00Z',
  action: 'evaluate',
  url: 'https://example.com/list',
  origin: 'https://example.com',
  result: { ok: true },
  scriptSummary: 'return document.title',
  outcome: 'ok',
  durationMs: 42,
  ...over,
})

async function renderPage(
  opts: {
    pending?: BrowserConfirmation[]
    activity?: { items: BrowserActivityItem[]; nextCursor?: string }
    policy?: BrowserPolicy
    devices?: Partial<BrowserDeviceList>
    errors?: Array<[readonly unknown[], unknown]>
    lng?: string
  } = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  const errKeys = new Set((opts.errors ?? []).map(([k]) => JSON.stringify(k)))
  const failed = (k: readonly unknown[]) => errKeys.has(JSON.stringify(k))
  if (!failed(CONFIRMATIONS_QUERY_KEY)) qc.setQueryData(CONFIRMATIONS_QUERY_KEY, { items: opts.pending ?? [] })
  if (!failed(ACTIVITY_QUERY_KEY)) {
    const page = {
      items: opts.activity?.items ?? [],
      ...(opts.activity?.nextCursor ? { nextCursor: opts.activity.nextCursor } : {}),
    }
    qc.setQueryData(ACTIVITY_QUERY_KEY, { pages: [page], pageParams: [undefined] })
  }
  if (!failed(POLICY_QUERY_KEY)) qc.setQueryData(POLICY_QUERY_KEY, opts.policy ?? policy())
  qc.setQueryData(DEVICE_LIST_QUERY_KEY, {
    enabled: true,
    available: true,
    devices: [],
    extension: { version: '0.2.0', downloadUrl: '/browser/extension.zip' },
    ...opts.devices,
  })
  for (const [k, e] of opts.errors ?? [])
    await qc.prefetchQuery({
      queryKey: k,
      queryFn: async () => {
        throw e
      },
      retry: false,
    })
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <BrowserPage />
      </RendererProvider>
    </QueryClientProvider>,
    opts.lng ?? 'zh-CN',
  )
}

const buttonTag = (html: string, action: string) =>
  new RegExp(`<button[^>]*data-action="${action}"[^>]*>`).exec(html)?.[0] ?? ''

describe('/me/browser：顶部状态、断开全部连接与页面结构', () => {
  it('空白状态：安装引导 + 唯一主按钮「连接这台浏览器」+ 断开全部连接 + 待确认空态 + 活动空态 + 黑名单只读摘要', async () => {
    const html = await renderPage()
    expect(html).toContain('我的浏览器')
    // 顶部状态
    expect(html).toContain('data-zk="browser-status"')
    expect(html).toContain('当前没有正在进行的浏览器操作')
    expect(html).toContain('正在调试此浏览器')
    // 未连接：安装引导（下载 + Chrome/Edge 步骤）与唯一主按钮「连接这台浏览器」
    expect(html).toContain('第 1 步：安装浏览器插件')
    expect(html).toContain('href="/browser/extension.zip"')
    expect(html).toContain('chrome://extensions')
    expect(buttonTag(html, 'browser-pair-start')).toContain('ant-btn-primary')
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
    // 断开全部连接（危险确认：Popconfirm 包裹，次要样式）
    expect(html).toContain('data-action="browser-stop-all"')
    expect(buttonTag(html, 'browser-stop-all')).not.toContain('ant-btn-primary')
    // 待确认与活动空态
    expect(html).toContain('没有待确认请求')
    expect(html).toContain('还没有浏览器活动')
    // 只读黑名单摘要
    expect(html).toContain('默认名单')
    expect(html).toContain('共 2 个受限站点')
    expect(html).toContain('硬禁止项')
    expect(html).toContain('chrome://')
    expect(html).toContain('file://')
  })

  it('有待确认请求：顶部状态提示「待确认请求 · 助理正在操作浏览器」，卡片展示站点与允许/拒绝；仍只有一个主按钮', async () => {
    const html = await renderPage({ pending: [pending({ expiresAt: new Date(Date.now() + 30_000).toISOString() })] })
    expect(html).toContain('data-zk="browser-status"')
    expect(html).toContain('待确认请求')
    expect(html).toContain('助理正在操作浏览器')
    expect(html).toContain('站点授权（首次访问）')
    expect(html).toContain('https://example.com')
    expect(html).toContain('data-action="pending-allow"')
    expect(html).toContain('data-action="pending-deny"')
    expect(html).toContain('查看脚本全文')
    // 唯一主按钮仍是连接按钮（卡片按钮为次要样式）
    expect((html.match(/ant-btn-primary/g) ?? []).length).toBe(1)
    expect(buttonTag(html, 'pending-allow')).not.toContain('ant-btn-primary')
  })

  it('最近有活动：顶部状态提示「助理正在操作浏览器」；活动列表展示动作/站点/摘要/结果/耗时与分页', async () => {
    const recent = new Date(Date.now() - 5_000).toISOString()
    const html = await renderPage({
      activity: {
        items: [
          activity({ at: recent, action: 'evaluate', outcome: 'ok', durationMs: 42 }),
          activity({ at: recent, action: 'grant', outcome: 'denied', scriptSummary: undefined }),
          activity({ at: recent, action: 'confirm', outcome: 'error', scriptSummary: undefined }),
        ],
        nextCursor: 'c2',
      },
    })
    expect(html).toContain('data-zk="browser-status"')
    expect(html).toContain('助理正在操作浏览器')
    expect(html).toContain('执行脚本')
    expect(html).toContain('站点授权')
    expect(html).toContain('请求确认')
    expect(html).toContain('https://example.com')
    expect(html).toContain('return document.title')
    expect(html).toContain('成功')
    expect(html).toContain('已拒绝')
    expect(html).toContain('出错')
    expect(html).toContain('42 ms')
    expect(html).toContain('data-action="activity-load-more"')
  })

  it('黑名单读取 403 时降级为静态说明（普通用户也能理解硬禁止与默认黑名单）', async () => {
    const html = await renderPage({
      errors: [[POLICY_QUERY_KEY, new ApiError(403, { code: 'forbidden', message: '无权限', retryable: false })]],
    })
    expect(html).toContain('站点黑名单由平台管理员维护')
    expect(html).toContain('file://')
    expect(html).not.toContain('data-action="policy-retry"')
  })

  it('待确认 / 活动读取失败：各自显示可重试的错误态，页面其余部分仍可用', async () => {
    const html = await renderPage({
      errors: [
        [
          CONFIRMATIONS_QUERY_KEY,
          new ApiError(503, { code: 'unavailable', message: '浏览器桥未启用', retryable: true }),
        ],
        [ACTIVITY_QUERY_KEY, new ApiError(503, { code: 'unavailable', message: '浏览器桥未启用', retryable: true })],
      ],
    })
    expect(html).toContain('我的浏览器')
    expect((html.match(/data-state="error"/g) ?? []).length).toBeGreaterThanOrEqual(2)
    expect(html).toContain('data-action="browser-stop-all"')
  })

  it('加载中：显示骨架屏而不是空状态', async () => {
    const qc = new QueryClient()
    const html = await renderHtml(
      <QueryClientProvider client={qc}>
        <RendererProvider client={never}>
          <BrowserPage />
        </RendererProvider>
      </QueryClientProvider>,
    )
    expect(html).toContain('ant-skeleton')
    expect(html).toContain('我的浏览器')
  })
})

describe('连接浏览器卡片', () => {
  it('已连接：显示「已连接：Chrome · 设备名」、在线状态与移除；连接按钮降为次要', async () => {
    const html = await renderPage({
      devices: {
        devices: [
          {
            id: 'd1',
            name: 'Windows',
            browser: 'chrome',
            online: true,
            connectedAt: '2026-12-15T00:00:00Z',
            createdAt: '2026-12-01T00:00:00Z',
          },
          {
            id: 'd2',
            name: 'macOS',
            browser: 'edge',
            online: false,
            lastSeenAt: '2026-12-14T00:00:00Z',
            createdAt: '2026-12-01T00:00:00Z',
          },
        ],
      },
    })
    expect(html).toContain('已连接：Chrome · Windows')
    expect(html).toContain('Edge · macOS')
    expect(html).toContain('最近在线')
    expect((html.match(/data-action="browser-device-revoke"/g) ?? []).length).toBe(2)
    expect(buttonTag(html, 'browser-pair-start')).not.toContain('ant-btn-primary')
    expect(html).not.toContain('第 1 步：安装浏览器插件')
  })

  it('连接码面板：连接码、剩余时间、插件确认提示与手动输入兜底；过期后可重新生成', async () => {
    const pairing = { code: 'ABCD-EFGH', expiresAt: iso(125), bridgeUrl: 'wss://paas.example.com/browser/bridge' }
    const html = await renderHtml(<PairingPanel pairing={pairing} now={NOW} onCancel={() => {}} onRetry={() => {}} />)
    expect(html).toContain('ABCD-EFGH')
    expect(html).toContain('2 分 5 秒内有效')
    expect(html).toContain('将这台浏览器连接到本平台')
    expect(html).toContain('paas.example.com')
    const expired = await renderHtml(
      <PairingPanel pairing={pairing} now={NOW + 200_000} onCancel={() => {}} onRetry={() => {}} />,
    )
    expect(expired).toContain('连接码已过期')
    expect(expired).toContain('data-action="browser-pair-retry"')
  })

  it('管理员关闭 / 平台未启用：说明原因，不出现连接按钮', async () => {
    const off = await renderPage({ devices: { enabled: false } })
    expect(off).toContain('管理员已关闭浏览器连接')
    expect(off).not.toContain('data-action="browser-pair-start"')
    const na = await renderPage({ devices: { available: false } })
    expect(na).toContain('平台尚未启用浏览器连接')
  })
})

describe('待确认卡片（PendingCard）', () => {
  it('domain_grant：业务化种类、站点/URL、脚本全文（转义展示）、倒计时与允许/拒绝', async () => {
    const html = await renderHtml(
      <PendingCard
        item={pending({ script: "const x = '<b>hi</b>'" })}
        now={NOW}
        deciding={null}
        decided={undefined}
        onDecide={() => {}}
      />,
    )
    expect(html).toContain('站点授权（首次访问）')
    expect(html).toContain('https://example.com')
    expect(html).toContain('https://example.com/page')
    expect(html).toContain('剩余 30 秒')
    expect(html).toContain('到期时间：')
    expect(html).toContain('查看脚本全文')
    // 脚本全文按纯文本展示，不解释 HTML
    expect(html).toContain('&lt;b&gt;hi&lt;/b&gt;')
    expect(html).not.toContain('<b>hi</b>')
    expect(html).toContain('data-action="pending-allow"')
    expect(html).toContain('data-action="pending-deny"')
    expect(buttonTag(html, 'pending-allow')).not.toContain('disabled')
  })

  it('network_request：展示方法、URL 与资源类型；可空字段缺失时不显示空标签', async () => {
    const html = await renderHtml(
      <PendingCard
        item={pending({
          kind: 'network_request',
          method: 'POST',
          resourceType: 'xhr',
          url: 'https://api.example.com/orders',
        })}
        now={NOW}
        deciding={null}
        decided={undefined}
        onDecide={() => {}}
      />,
    )
    // 网络确认：脚本已执行到此处、请求已暂停等待允许/拒绝；不是“待执行脚本”或“允许这次请求”
    expect(html).toContain('网络请求确认（脚本已执行，请求已暂停）')
    expect(html).toContain('脚本已执行到此处，网络请求已暂停，等待你允许或拒绝。')
    expect(html).toContain('这是脚本运行中发起的非只读 / 跨站请求：脚本已执行到这一步，请求已暂停')
    expect(html).toContain('允许只放行这一次请求，拒绝会中止该请求')
    expect(html).toContain('已执行到暂停处的脚本（只读展示，不会继续执行）')
    expect(html).not.toContain('允许这次请求？')
    expect(html).not.toContain('待执行脚本（只读展示，尚未执行）')
    expect(html).toContain('POST')
    expect(html).toContain('xhr')
    expect(html).toContain('https://api.example.com/orders')
    // 站点授权文案不应出现
    expect(html).not.toContain('站点授权（首次访问）')
  })

  it('domain_grant：文案仍是「允许本次会话操作此站点」+ 脚本尚未执行说明（与网络确认区分）', async () => {
    const html = await renderHtml(
      <PendingCard
        item={pending({ kind: 'domain_grant' })}
        now={NOW}
        deciding={null}
        decided={undefined}
        onDecide={() => {}}
      />,
    )
    expect(html).toContain('允许本次会话操作此站点？')
    expect(html).toContain('脚本尚未执行；允许后本次会话可操作该站点，断开连接即失效。')
    expect(html).toContain('待执行脚本（只读展示，尚未执行）')
    expect(html).not.toContain('网络请求已暂停')
    expect(html).not.toContain('脚本已执行到此处')
  })

  it('已处理（decided）与已过期：按钮禁用并展示结果，不再可操作', async () => {
    const allowed = await renderHtml(
      <PendingCard item={pending()} now={NOW} deciding={null} decided="allowed" onDecide={() => {}} />,
    )
    expect(allowed).toContain('已允许')
    expect(buttonTag(allowed, 'pending-allow')).toContain('disabled')
    expect(buttonTag(allowed, 'pending-deny')).toContain('disabled')

    const expired = await renderHtml(
      <PendingCard
        item={pending({ expiresAt: iso(-1) })}
        now={NOW}
        deciding={null}
        decided={undefined}
        onDecide={() => {}}
      />,
    )
    expect(expired).toContain('已过期')
    expect(buttonTag(expired, 'pending-allow')).toContain('disabled')
    expect(buttonTag(expired, 'pending-deny')).toContain('disabled')
  })
})

describe('活动时间线组件（ActivityList）', () => {
  it('业务化动作与结果；未知动作/结果不展示原始枚举值；时间按统一格式显示', async () => {
    const html = await renderHtml(
      <ActivityList
        items={[
          activity(),
          activity({
            action: 'grant',
            outcome: 'denied',
            scriptSummary: undefined,
            origin: undefined,
            url: 'https://other.example/x',
          }),
          activity({
            action: 'weird',
            outcome: undefined,
            scriptSummary: undefined,
            durationMs: undefined,
            origin: undefined,
            url: 'https://unknown.example/a',
          }),
        ]}
        loading={false}
        error={undefined}
        hasMore={false}
        loadingMore={false}
        onLoadMore={() => {}}
        onRetry={() => {}}
      />,
    )
    expect(html).toContain('执行脚本')
    expect(html).toContain('站点授权')
    expect(html).toContain('成功')
    expect(html).toContain('已拒绝')
    expect(html).toContain('42 ms')
    expect(html).toContain('other.example')
    expect(html).toContain('其他动作')
    expect(html).toContain('未知')
    expect(html).not.toContain('weird')
    expect(html).not.toContain('2026-12-15T00:00:00Z')
  })

  it('空态、加载中、错误态与加载更多', async () => {
    const empty = await renderHtml(
      <ActivityList
        items={[]}
        loading={false}
        error={undefined}
        hasMore={false}
        loadingMore={false}
        onLoadMore={() => {}}
        onRetry={() => {}}
      />,
    )
    expect(empty).toContain('data-zk="empty"')
    expect(empty).toContain('还没有浏览器活动')

    const loading = await renderHtml(
      <ActivityList
        items={[]}
        loading
        error={undefined}
        hasMore={false}
        loadingMore={false}
        onLoadMore={() => {}}
        onRetry={() => {}}
      />,
    )
    expect(loading).toContain('ant-skeleton')

    const error = await renderHtml(
      <ActivityList
        items={[]}
        loading={false}
        error={new ApiError(503, { code: 'unavailable', message: '浏览器桥未启用', retryable: true })}
        hasMore={false}
        loadingMore={false}
        onLoadMore={() => {}}
        onRetry={() => {}}
      />,
    )
    expect(error).toContain('data-state="error"')
    expect(error).toContain('data-action="retry"')

    const more = await renderHtml(
      <ActivityList
        items={[activity()]}
        loading={false}
        error={undefined}
        hasMore
        loadingMore={false}
        onLoadMore={() => {}}
        onRetry={() => {}}
      />,
    )
    expect(more).toContain('data-action="activity-load-more"')
    expect(more).toContain('加载更多')
  })
})

describe('只读黑名单摘要（BrowserPolicyReadonly）', () => {
  it('显示当前名单类型、站点数、可展开名单与硬禁止项', async () => {
    const html = await renderHtml(<BrowserPolicyReadonly policy={policy()} loading={false} />)
    expect(html).toContain('默认名单')
    expect(html).toContain('共 2 个受限站点')
    expect(html).toContain('查看黑名单（2 条）')
    expect(html).toContain('硬禁止项')
    expect(html).toContain('chrome://')
    expect(html).toContain('file://')
  })

  it('自定义空名单：提示仅硬禁止项生效；非 403 读取失败时给出说明与重试', async () => {
    const empty = await renderHtml(
      <BrowserPolicyReadonly policy={policy({ siteBlocklist: [], isDefault: false })} loading={false} />,
    )
    expect(empty).toContain('自定义名单')
    expect(empty).toContain('当前没有自定义黑名单条目')

    const failed = await renderHtml(
      <BrowserPolicyReadonly
        loading={false}
        error={new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true })}
        onRetry={() => {}}
      />,
    )
    expect(failed).toContain('站点黑名单读取失败')
    expect(failed).toContain('站点黑名单由平台管理员维护')
    expect(failed).toContain('data-action="policy-retry"')
  })

  it('加载中显示骨架屏', async () => {
    const html = await renderHtml(<BrowserPolicyReadonly loading />)
    expect(html).toContain('ant-skeleton')
  })

  describe('活动时间线展示 result（纯文本安全渲染、长内容折叠、空/敏感隐藏）', () => {
    const renderActivity = (items: BrowserActivityItem[]) =>
      renderHtml(
        <ActivityList
          items={items}
          loading={false}
          error={undefined}
          hasMore={false}
          loadingMore={false}
          onLoadMore={() => {}}
          onRetry={() => {}}
        />,
      )

    it('短结果：行内纯文本展示（结果标签 + 文本 + title）；HTML 按文本转义，不解释为 HTML', async () => {
      const html = await renderActivity([activity({ result: '页面标题：合同管理', scriptSummary: undefined })])
      expect(html).toContain('data-zk="activity-result"')
      expect(html).toContain('结果')
      expect(html).toContain('页面标题：合同管理')
      expect(html).toContain('title="页面标题：合同管理"')

      const xss = '<img src=x onerror="alert(1)"><script>alert(2)</script>'
      const htmlXss = await renderActivity([activity({ result: xss, scriptSummary: undefined })])
      expect(htmlXss).toContain('data-zk="activity-result"')
      // 作为文本节点转义，禁止拼接为 HTML
      expect(htmlXss).toContain('&lt;img src=x onerror=')
      expect(htmlXss).toContain('&lt;script&gt;alert(2)&lt;/script&gt;')
      expect(htmlXss).not.toContain('<img src=x')
      expect(htmlXss).not.toContain('<script>alert(2)</script>')
    })

    it('对象/数组/数字/布尔结果：JSON/文本展示；空结果（null/空串/空对象/空数组）不展示', async () => {
      const obj = await renderActivity([activity({ result: { ok: true, count: 2 }, scriptSummary: undefined })])
      expect(obj).toContain('data-zk="activity-result"')
      expect(obj).toContain('{&quot;ok&quot;:true,&quot;count&quot;:2}')
      const num = await renderActivity([activity({ result: 0, scriptSummary: undefined })])
      expect(num).toContain('data-zk="activity-result"')
      expect(num).toContain('>0<')
      const bool = await renderActivity([activity({ result: false, scriptSummary: undefined })])
      expect(bool).toContain('>false<')

      for (const empty of [null, '', {}, []]) {
        const html = await renderActivity([activity({ result: empty, scriptSummary: undefined })])
        expect(html).not.toContain('data-zk="activity-result"')
        expect(html).not.toContain('data-zk="activity-result-details"')
      }
    })

    it('长结果（>160 字符或含换行）：单行截断预览 + title 全文 + 可展开全文', async () => {
      const long = `第一行 ${'A'.repeat(200)}\n第二行`
      const html = await renderActivity([activity({ result: long, scriptSummary: undefined })])
      expect(html).toContain('data-zk="activity-result-details"')
      expect(html).toContain('data-zk="activity-result-preview"')
      expect(html).toContain('展开全部')
      expect(html).toContain('data-zk="activity-result-full"')
      // 预览折叠空白并截断到 80 字符 + …；完整内容在 title 与 <pre> 中
      expect(html).toContain(`title="${long}"`)
      expect(html).toContain(`第一行 ${'A'.repeat(76)}…`)
      // 展开区包含完整文本（第二行在 <pre> 中）
      expect(html).toContain('第二行')
      expect(html).not.toContain('data-zk="activity-result"')
    })

    it('敏感结果不展示：JWT/Bearer/密码赋值整段隐藏；对象敏感字段剔除，剔除后为空则不展示', async () => {
      const jwt = 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1MSJ9.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c'
      for (const sensitive of [jwt, 'Bearer abc.def.ghi', 'password=hunter2', 'token: SECRET-TOKEN']) {
        const html = await renderActivity([activity({ result: sensitive, scriptSummary: undefined })])
        expect(html).not.toContain('data-zk="activity-result"')
        expect(html).not.toContain('data-zk="activity-result-details"')
        expect(html).not.toContain('SECRET-TOKEN')
      }
      const onlySecret = await renderActivity([
        activity({ result: { token: 'SUPER_SECRET_TOKEN', cookie: 'sid=1' }, scriptSummary: undefined }),
      ])
      expect(onlySecret).not.toContain('data-zk="activity-result"')
      expect(onlySecret).not.toContain('SUPER_SECRET_TOKEN')
      expect(onlySecret).not.toContain('sid=1')

      const mixed = await renderActivity([
        activity({
          result: { ok: true, token: 'SUPER_SECRET_TOKEN', nested: { password: 'p', name: 'n' } },
          scriptSummary: undefined,
        }),
      ])
      expect(mixed).toContain('data-zk="activity-result"')
      expect(mixed).toContain('{&quot;ok&quot;:true,&quot;nested&quot;:{&quot;name&quot;:&quot;n&quot;}}')
      expect(mixed).not.toContain('SUPER_SECRET_TOKEN')
    })
  })
})
