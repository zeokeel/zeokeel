import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import {
  AuthPromptBody,
  CatalogEmpty,
  CatalogItemView,
  ConnectorCardView,
  ConnectorDetailBody,
} from './ConnectorViews.tsx'
import type { CatalogItem, ConnectorCard, ConnectorDetail } from './connectors.ts'

const card = (over: Partial<ConnectorCard> = {}): ConnectorCard => ({
  name: 'demo',
  title: '演示连接器',
  vendor: '演示公司',
  description: '查看演示日程',
  version: '1.0.0',
  iconData: '',
  abilities: ['消息', '日历'],
  status: 'available',
  statusText: '可用',
  hint: '通过公司演示应用',
  action: 'detail',
  mode: 'org',
  modeText: '通过公司演示应用',
  authOptions: [],
  enabled: true,
  ...over,
})

const TECH = /token|OAuth|scope|CLI|platform\.connector/i

describe('连接器卡片（五种状态，第 23.5.7.2 节）', () => {
  it('可用：绿点、能做的事、详情按钮', async () => {
    const html = await renderHtml(
      <ConnectorCardView card={card({ lastUsedAt: '2026-12-16T02:32:00Z' })} onAction={() => {}} />,
    )
    expect(html).toContain('data-status="available"')
    expect(html).toContain('可用')
    expect(html).toContain('消息 · 日历')
    expect(html).toContain('data-action="connector-detail"')
    expect(html).toContain('最近使用')
    expect(html).not.toMatch(TECH)
  })
  it('随连接器提供的技能（ADR-419）：生效时说条数；未授权时提示授权后生效；未开通时不显示', async () => {
    const sk = [{ key: 'demo/overview', name: 'overview', title: '演示使用总览', description: '先读', overview: true }]
    const on = await renderHtml(
      <ConnectorCardView card={card({ skills: sk, skillsActive: true })} onAction={() => {}} />,
    )
    expect(on).toContain('带 1 项技能')
    expect(on).toContain('data-action="connector-skills-view"')
    const nc = await renderHtml(
      <ConnectorCardView
        card={card({
          status: 'not_connected',
          action: 'authorize',
          skills: sk,
          skillsActive: false,
          skillsHint: '授权演示连接器后，助理会按这些技能帮你处理演示连接器里的事',
        })}
        onAction={() => {}}
      />,
    )
    expect(nc).toContain('授权演示连接器后')
    const off = await renderHtml(
      <ConnectorCardView card={card({ status: 'not_enabled', action: 'none', skills: [] })} onAction={() => {}} />,
    )
    expect(off).not.toContain('connector-skills-note')
  })
  it('未连接：一句需要做什么 + 授权；过期：需要重新授权 + 重新授权；出错：原因 + 重试', async () => {
    const nc = await renderHtml(
      <ConnectorCardView
        card={card({
          status: 'not_connected',
          statusText: '未连接',
          hint: '需要你用演示账号授权一次',
          action: 'authorize',
        })}
        onAction={() => {}}
      />,
    )
    expect(nc).toContain('需要你用演示账号授权一次')
    expect(nc).toContain('data-action="connector-authorize"')
    const ex = await renderHtml(
      <ConnectorCardView
        card={card({ status: 'expired', statusText: '需要重新授权', action: 'reauthorize' })}
        onAction={() => {}}
      />,
    )
    expect(ex).toContain('需要重新授权')
    expect(ex).toContain('data-action="connector-reauthorize"')
    const er = await renderHtml(
      <ConnectorCardView
        card={card({ status: 'error', statusText: '连接出错', hint: '对方服务连不上', action: 'retry' })}
        onAction={() => {}}
      />,
    )
    expect(er).toContain('对方服务连不上')
    expect(er).toContain('data-action="connector-retry"')
    // 出错时也能看原因（详情）
    expect(er).toContain('data-action="connector-detail"')
  })
  it('管理员未开通：灰色卡片、固定文案、没有按钮', async () => {
    const html = await renderHtml(
      <ConnectorCardView
        card={card({ status: 'not_enabled', statusText: '管理员还没有开通', action: 'none' })}
        onAction={() => {}}
      />,
    )
    expect(html).toContain('data-muted="true"')
    expect(html).toContain('管理员还没有开通')
    expect(html).not.toContain('data-action="connector-')
  })
})

const detail = (over: Partial<ConnectorDetail> = {}): ConnectorDetail => ({
  ...card(),
  method: '通过公司演示应用，你不需要授权',
  groups: { read: ['查看日程'], selfWrite: ['改自己的日程'], outbound: ['发消息'] },
  recent: [{ at: '2026-12-16T02:00:00Z', summary: '查看明天的日程', kind: 'read', ok: true }],
  rules: [],
  tech: { version: '1.0.0', license: 'MIT', vendor: '演示公司', domains: ['open.demo.cn'] },
  ...over,
})

describe('连接器详情抽屉', () => {
  it('连接方式、三组能做的事（对外发送标注会先确认）、最近使用、免确认规则空态、技术信息折叠、断开', async () => {
    const html = await renderHtml(<ConnectorDetailBody detail={detail({ mode: 'personal' })} onDisconnect={() => {}} />)
    expect(html).toContain('通过公司演示应用，你不需要授权')
    expect(html).toContain('只读')
    expect(html).toContain('改我的东西')
    expect(html).toContain('对外发送')
    expect(html).toContain('发送前会让你确认')
    expect(html).toContain('查看明天的日程')
    expect(html).toContain('还没有免确认的规则')
    expect(html).toContain('技术信息')
    expect(html).toContain('data-action="connector-disconnect"')
  })
  it('企业身份（不需要个人授权）不显示断开；没有使用记录显示空态', async () => {
    const html = await renderHtml(
      <ConnectorDetailBody detail={detail({ recent: [], mode: 'org' })} onDisconnect={() => {}} />,
    )
    expect(html).toContain('还没有使用记录')
    expect(html).not.toContain('data-action="connector-disconnect"')
    const p = await renderHtml(<ConnectorDetailBody detail={detail({ mode: 'personal' })} onDisconnect={() => {}} />)
    expect(p).toContain('data-action="connector-disconnect"')
  })
})

describe('授权弹窗内容', () => {
  const prompt = {
    state: 's1',
    status: 'pending' as const,
    kind: 'device' as const,
    url: 'https://auth.demo.cn/device?code=ABCD',
    userCode: 'ABCD-1234',
    expiresAt: '2026-12-16T10:09:42Z',
  }
  const now = Date.parse('2026-12-16T10:00:00Z')
  it('电脑：二维码 + 步骤 + 链接（复制 / 新窗口）+ 倒计时', async () => {
    const html = await renderHtml(
      <AuthPromptBody
        title="演示连接器"
        prompt={prompt}
        status="pending"
        now={now}
        mobile={false}
        onRetry={() => {}}
      />,
    )
    expect(html).toContain('data-zk="connector-auth-qr"')
    expect(html).toContain('https://auth.demo.cn/device?code=ABCD')
    expect(html).toContain('data-action="connector-auth-copy"')
    expect(html).toContain('data-action="connector-auth-open"')
    expect(html).toContain('ABCD-1234')
    expect(html).toContain('9:42')
    expect(html).not.toMatch(TECH)
  })
  it('扫码步骤写清用哪个应用扫（r7 遗留 5）', async () => {
    const one = (title: string) =>
      renderHtml(
        <AuthPromptBody title={title} prompt={prompt} status="pending" now={now} mobile={false} onRetry={() => {}} />,
      )
    expect(await one('钉钉')).toContain('用手机钉钉扫码')
    expect(await one('飞书')).toContain('用手机飞书扫码')
    expect(await one('企业微信')).toContain('用手机企业微信扫码')
  })
  it('飞书两步授权（ADR-493）：第一步打开应用设置页面（不显示二维码），第二步登录', async () => {
    const link = await renderHtml(
      <AuthPromptBody
        title="飞书"
        prompt={{
          state: 's1',
          status: 'pending',
          kind: 'link',
          step: 'link_app',
          url: 'https://open.feishu.cn/page/cli?code=1',
        }}
        status="pending"
        now={now}
        mobile={false}
        onRetry={() => {}}
      />,
    )
    expect(link).toContain('第 1 步（共 2 步）')
    expect(link).toContain('新建或选择一个应用')
    expect(link).not.toContain('data-zk="connector-auth-qr"')
    expect(link).toContain('data-action="connector-auth-open"')
    const sign = await renderHtml(
      <AuthPromptBody
        title="飞书"
        prompt={{ ...prompt, step: 'sign_in' }}
        status="pending"
        now={now}
        mobile={false}
        onRetry={() => {}}
      />,
    )
    expect(sign).toContain('第 2 步（共 2 步）')
    expect(sign).toContain('data-zk="connector-auth-qr"')
  })
  it('手机：不显示二维码，只给打开按钮', async () => {
    const html = await renderHtml(
      <AuthPromptBody title="演示连接器" prompt={prompt} status="pending" now={now} mobile onRetry={() => {}} />,
    )
    expect(html).not.toContain('data-zk="connector-auth-qr"')
    expect(html).toContain('data-action="connector-auth-open"')
  })
  it('过期：重新获取；完成：已连接；拒绝：显示原因', async () => {
    const ex = await renderHtml(
      <AuthPromptBody
        title="演示连接器"
        prompt={prompt}
        status="expired"
        now={now}
        mobile={false}
        onRetry={() => {}}
      />,
    )
    expect(ex).toContain('data-action="connector-auth-retry"')
    expect(ex).toContain('重新获取')
    const done = await renderHtml(
      <AuthPromptBody title="演示连接器" prompt={prompt} status="done" now={now} mobile={false} onRetry={() => {}} />,
    )
    expect(done).toContain('已连接')
    const denied = await renderHtml(
      <AuthPromptBody
        title="演示连接器"
        prompt={prompt}
        status="denied"
        message="你在手机上拒绝了授权"
        now={now}
        mobile={false}
        onRetry={() => {}}
      />,
    )
    expect(denied).toContain('你在手机上拒绝了授权')
  })
})

const item = (over: Partial<CatalogItem> = {}): CatalogItem => ({
  name: 'demo',
  title: '演示连接器',
  vendor: '演示公司',
  description: '查看演示日程',
  version: '1.0.0',
  license: 'MIT',
  iconData: '',
  versions: [{ version: '1.0.0', importedAt: '2026-12-01T00:00:00Z', current: true }],
  problems: [],
  enterpriseApp: { kind: 'feishu', title: '飞书', configured: false },
  supportsPersonal: true,
  supportsOrg: true,
  grants: [],
  options: { enabled: true, allowPersonalAuth: true, allowSessionRule: true },
  usage: { connected: 3, calls7d: 42, outbound7d: 5 },
  ...over,
})

describe('连接器目录', () => {
  it('使用情况：三项各自不断行，窄宽下只在项与项之间换行（r7 遗留 4）', async () => {
    const html = await renderHtml(
      <CatalogItemView item={item()} onGrant={() => {}} onOptions={() => {}} onCheck={() => {}} />,
    )
    const usage = html.match(/data-zk="catalog-usage"[^>]*>(.*?)<\/span><\/div>/)?.[1] ?? ''
    const parts = [...usage.matchAll(/<span data-zk="catalog-usage-part"[^>]*style="([^"]*)"[^>]*>([^<]*)<\/span>/g)]
    expect(parts.map((p) => p[2])).toEqual(['3 人已连接', '近 7 天 42 次', '对外发送 5 次'])
    for (const p of parts) expect(p[1]).toContain('white-space:nowrap')
    expect(html).toMatch(/data-zk="catalog-usage"[^>]*style="[^"]*flex-wrap:wrap/)
  })
  it('一行：名称版本许可证、状态、企业应用去配置、开放给、选项、使用情况', async () => {
    const html = await renderHtml(
      <CatalogItemView item={item()} onGrant={() => {}} onOptions={() => {}} onCheck={() => {}} />,
    )
    expect(html).toContain('演示连接器')
    expect(html).toContain('1.0.0')
    expect(html).toContain('MIT')
    expect(html).toContain('已导入')
    // 需要飞书等凭据时说明用的是哪份凭据；没配置时去登录方式配置（用户追加 3）
    expect(html).toContain('使用飞书登录的应用凭据')
    expect(html).toContain('去登录方式配置')
    expect(html).toContain('href="/admin/login-methods"')
    expect(html).toContain('全员')
    expect(html).toContain('允许员工用自己的账号授权')
    expect(html).toContain('允许“这次对话不用再问”')
    expect(html).toContain('3 人已连接')
    expect(html).toContain('近 7 天 42 次')
    expect(html).toContain('对外发送 5 次')
    expect(html).toContain('data-action="connector-grant-edit"')
    expect(html).toContain('data-action="connector-check"')
  })
  it('全员开放、企业应用已配置；只支持企业身份时不显示个人授权选项；问题列出', async () => {
    const html = await renderHtml(
      <CatalogItemView
        item={item({
          grants: [{ subjectType: 'all', label: '全员' }],
          enterpriseApp: { kind: 'wecom_bot', title: '企业微信智能机器人', configured: true },
          supportsPersonal: false,
          problems: ['缺少这台服务器能运行的程序'],
        })}
        onGrant={() => {}}
        onOptions={() => {}}
        onCheck={() => {}}
      />,
    )
    expect(html).toContain('全员')
    expect(html).toContain('已配置')
    // 企业微信智能机器人的凭据在企业机器人渠道里填，不说"登录"
    expect(html).not.toContain('登录的应用凭据')
    expect(html).not.toContain('允许员工用自己的账号授权')
    expect(html).toContain('缺少这台服务器能运行的程序')
  })
  it('连通性检查通过：写"能连上钉钉的服务器"，不带厂商工具名（r7 走查：原来是"能连上 钉钉（dws，DingTalk Workspace CLI）"）', async () => {
    const html = await renderHtml(
      <CatalogItemView
        item={item({ title: '钉钉', vendor: '钉钉（dws，DingTalk Workspace CLI）' })}
        check={{ ok: true, items: [{ domain: 'api.dingtalk.com', ok: true, message: '可以访问' }] }}
        onGrant={() => {}}
        onOptions={() => {}}
        onCheck={() => {}}
      />,
    )
    expect(html).toContain('能连上钉钉的服务器')
    expect(html).not.toContain('CLI')
  })
  it('员工自己授权的连接器（ADR-493）：没有企业应用一行；启用开关；关闭后标出已关闭', async () => {
    const on = await renderHtml(
      <CatalogItemView
        item={item({ enterpriseApp: null, supportsOrg: false })}
        onGrant={() => {}}
        onOptions={() => {}}
        onCheck={() => {}}
      />,
    )
    expect(on).not.toContain('去登录方式配置')
    expect(on).not.toContain('登录的应用凭据')
    expect(on).toContain('data-action="connector-admin-enabled"')
    expect(on).toContain('员工用自己的账号授权')
    const off = await renderHtml(
      <CatalogItemView
        item={item({
          enterpriseApp: null,
          supportsOrg: false,
          options: { enabled: false, allowPersonalAuth: false, allowSessionRule: true },
        })}
        onGrant={() => {}}
        onOptions={() => {}}
        onCheck={() => {}}
      />,
    )
    expect(off).toContain('已关闭')
  })
  it('空目录：说明 + 导入命令可复制', async () => {
    const html = await renderHtml(<CatalogEmpty command="zeokeel connector import zeokeel-connectors-20261216.tar" />)
    expect(html).toContain('还没有导入连接器')
    expect(html).toContain('zeokeel connector import zeokeel-connectors-20261216.tar')
  })
})
