import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  APPS_PATH,
  appCredentialFromLogin,
  appCredentialPath,
  appEditTitle,
  appSaveArgs,
  authCountdown,
  CONNECT_ANSWER,
  type ConnectorCard,
  cardPrimary,
  connectDoneKey,
  connectorStepNotices,
  connectQuestionOf,
  customConnectionPath,
  type EnterpriseApp,
  grantArgs,
  grantMode,
  isAuthDone,
  isAuthFinal,
  isOrgDisabledError,
  legacyMcpTarget,
  loginSetupInfo,
  sessionMenu,
  statusTone,
  usesSummary,
} from './connectors.ts'

const card = (over: Partial<ConnectorCard> = {}): ConnectorCard => ({
  name: 'demo',
  title: '演示连接器',
  vendor: '演示',
  description: '',
  version: '1.0.0',
  iconData: '',
  abilities: [],
  status: 'available',
  statusText: '可用',
  hint: '',
  action: 'detail',
  mode: 'org',
  modeText: '通过公司演示',
  authOptions: [],
  enabled: true,
  ...over,
})

describe('连接器卡片（第 23.5.7.2 节）', () => {
  it('五种状态的颜色：绿 / 灰 / 橙 / 红 / 灰', () => {
    expect(statusTone('available')).toBe('success')
    expect(statusTone('not_connected')).toBe('neutral')
    expect(statusTone('expired')).toBe('warning')
    expect(statusTone('error')).toBe('error')
    expect(statusTone('not_enabled')).toBe('neutral')
  })

  it('主按钮：可用→详情，未连接→授权，过期→重新授权，出错→重试，管理员未开通→没有按钮', () => {
    expect(cardPrimary(card())).toBe('detail')
    expect(cardPrimary(card({ status: 'not_connected', action: 'authorize' }))).toBe('authorize')
    expect(cardPrimary(card({ status: 'expired', action: 'reauthorize' }))).toBe('reauthorize')
    expect(cardPrimary(card({ status: 'error', action: 'retry' }))).toBe('retry')
    // 管理员未开通：服务端即使给了按钮也不显示
    expect(cardPrimary(card({ status: 'not_enabled', action: 'authorize' }))).toBe('none')
    // 服务端没给动作时按状态兜底
    expect(cardPrimary(card({ status: 'expired', action: 'none' }))).toBe('reauthorize')
    expect(cardPrimary(card({ status: 'not_connected', action: 'none' }))).toBe('authorize')
  })
})

describe('授权弹窗', () => {
  it('倒计时：m:ss，过期为 0', () => {
    const now = Date.parse('2026-12-16T10:00:00Z')
    expect(authCountdown('2026-12-16T10:09:42Z', now)).toEqual({ seconds: 582, text: '9:42' })
    expect(authCountdown('2026-12-16T10:00:05Z', now)).toEqual({ seconds: 5, text: '0:05' })
    expect(authCountdown('2026-12-16T09:59:00Z', now)).toEqual({ seconds: 0, text: '0:00' })
    expect(authCountdown(undefined, now)).toBeUndefined()
  })
  it('结束状态：done / expired / denied / failed 停止轮询，pending 继续', () => {
    expect(isAuthFinal('pending')).toBe(false)
    for (const s of ['done', 'expired', 'denied', 'failed'] as const) expect(isAuthFinal(s)).toBe(true)
    expect(isAuthDone('done')).toBe(true)
    expect(isAuthDone('expired')).toBe(false)
  })
})

describe('连接器目录：开放范围', () => {
  it('全员优先；否则部门与用户组；空为不开放', () => {
    expect(grantMode([{ subjectType: 'all', label: '全员' }])).toBe('all')
    expect(grantMode([{ subjectType: 'department', subjectId: 'd1', label: '销售部' }])).toBe('some')
    // 没有设置开放范围 = 全员（ADR-493）
    expect(grantMode([])).toBe('all')
  })
  it('提交参数：全员只传一项 all；否则去掉重复与没选对象的项', () => {
    expect(grantArgs('demo', true, [{ subjectType: 'group', subjectId: 'g1', label: 'x' }])).toEqual({
      name: 'demo',
      grants: [{ subjectType: 'all' }],
    })
    expect(
      grantArgs('demo', false, [
        { subjectType: 'department', subjectId: 'd1', label: '销售部' },
        { subjectType: 'department', subjectId: 'd1', label: '销售部' },
        { subjectType: 'group', subjectId: 'g1', label: '项目组' },
        { subjectType: 'all', label: '全员' },
      ]),
    ).toEqual({
      name: 'demo',
      grants: [
        { subjectType: 'department', subjectId: 'd1' },
        { subjectType: 'group', subjectId: 'g1' },
      ],
    })
  })
})

describe('企业应用："用于" 清单', () => {
  it('统计开启的用途，na 不计入', () => {
    expect(
      usesSummary([
        { key: 'login', label: '登录', state: 'on', detail: '' },
        { key: 'directory', label: '通讯录', state: 'off', detail: '' },
        { key: 'notify', label: '通知', state: 'on', detail: '' },
        { key: 'connector', label: '连接器', state: 'na', detail: '' },
        { key: 'bot', label: '机器人', state: 'off', detail: '' },
      ]),
    ).toEqual({ on: 2, total: 4 })
  })
})

describe('企业应用：保存参数', () => {
  it('只传有值的字段（去空白）；密钥留空表示不修改', () => {
    expect(
      appSaveArgs('wecom', { appId: ' ww1 ', secret: '', agentId: '1000002', botId: 'bot1', botSecret: '  ' }),
    ).toEqual({
      kind: 'wecom',
      appId: 'ww1',
      agentId: '1000002',
      botId: 'bot1',
    })
  })
})

describe('输入框 "本次对话使用的连接器"', () => {
  it('只列可用且员工没关掉的连接器 + 已启用的自定义连接；统计本次对话关掉的数量', () => {
    const m = sessionMenu(
      [
        card({ name: 'a', sessionEnabled: true }),
        card({ name: 'b', sessionEnabled: false }),
        card({ name: 'c', status: 'not_connected' }),
        card({ name: 'd', enabled: false }),
      ],
      {
        allowed: true,
        servers: [
          { id: 's1', title: '工单', enabled: true, sessionEnabled: false },
          { id: 's2', title: '停用的', enabled: false },
        ],
      },
    )
    expect(m.connectors.map((c) => c.name)).toEqual(['a', 'b'])
    expect(m.custom.map((s) => s.id)).toEqual(['s1'])
    expect(m.off).toBe(2)
    expect(m.empty).toBe(false)
  })
  it('ADR-502：工具行小图标只取已授权、本对话在用的；没授权 / 过期 / 没开通的连接器与授权过期的自定义连接都不列', () => {
    const m = sessionMenu(
      [
        card({ name: 'a' }),
        card({ name: 'b', sessionEnabled: false }),
        card({ name: 'c', status: 'not_connected', action: 'authorize' }),
        card({ name: 'e', status: 'expired', action: 'reauthorize' }),
        card({ name: 'f', status: 'not_connected', enabled: false }),
        card({ name: 'g', status: 'not_enabled' }),
      ],
      {
        allowed: true,
        servers: [
          { id: 's1', title: '工单', enabled: true },
          { id: 's2', title: '关掉的', enabled: true, sessionEnabled: false },
          { id: 's3', title: '坏的', enabled: true, stdio: { installState: 'failed', needsInstall: true } },
          { id: 's4', title: '过期的', enabled: true, needsReauth: true },
        ],
      },
    )
    expect(m.active.map((x) => x.key)).toEqual(['a', 's1'])
    expect(m.active[0]).toMatchObject({ kind: 'connector', title: '演示连接器' })
    expect(m.active[1]).toMatchObject({ kind: 'custom', title: '工单', iconData: '' })
    expect(m.connectors.map((c) => c.name)).toEqual(['a', 'b'])
    expect(m.custom.map((s) => s.id)).toEqual(['s1', 's2', 's3'])
    expect('authorize' in m).toBe(false)
    // 只有没授权的连接器：工具行不给入口
    expect(sessionMenu([card({ name: 'c', status: 'not_connected' })], undefined).empty).toBe(true)
  })
  it('管理员关闭自定义连接时不列；全空时 empty', () => {
    const m = sessionMenu([], { allowed: false, servers: [{ id: 's1', title: 'x', enabled: true }] })
    expect(m.custom).toEqual([])
    expect(m.empty).toBe(true)
  })
})

describe('会话连接器菜单：启动或安装失败的自定义连接（r7 遗留 3）', () => {
  const stdio = (installState: 'installing' | 'ready' | 'failed', needsInstall: boolean) => ({
    installState,
    needsInstall,
  })
  it('装失败 / 启动失败的标为失败，不算 "已开启"，也不算本次对话关掉的', () => {
    const m = sessionMenu([], {
      allowed: true,
      servers: [
        { id: 's1', title: '装失败', enabled: true, stdio: stdio('failed', true) },
        { id: 's2', title: '起不来', enabled: true, stdio: stdio('failed', false) },
        { id: 's3', title: '上次启动出错', enabled: true, lastError: '没能启动', stdio: stdio('ready', true) },
        { id: 's4', title: '正常', enabled: true, stdio: stdio('ready', true) },
        { id: 's5', title: '网络地址出错', enabled: true, lastError: '连不上' },
        { id: 's6', title: '关掉又失败', enabled: true, sessionEnabled: false, stdio: stdio('failed', true) },
      ],
    })
    expect(m.custom.map((s) => [s.id, s.failed])).toEqual([
      ['s1', 'install'],
      ['s2', 'start'],
      ['s3', 'start'],
      ['s4', undefined],
      ['s5', undefined],
      ['s6', 'install'],
    ])
    expect(m.off).toBe(0)
  })
})

describe('legacyMcpTarget', () => {
  it('旧地址 /me/mcp-connections 跳到自定义连接组，保留 ?reauthorize= 等参数（ADR-380 直达不丢）', () => {
    expect(legacyMcpTarget('')).toBe('/me/connectors#custom')
    expect(legacyMcpTarget('?reauthorize=s1')).toBe('/me/connectors?reauthorize=s1#custom')
  })
  it('自定义连接的 "去查看" 跳到连接器页对应的卡片', () => {
    expect(customConnectionPath('0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a')).toBe(
      '/me/connectors?mcp=0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a#custom',
    )
  })
})

describe('连接器页的入口条件', () => {
  // 动态 import routes.tsx 会拉起整页依赖；并行跑全仓测试时 5 秒默认超时可能不够，显式放宽到 15 秒。
  it('有连接器、自定义连接或微信助理任一能力即可进入（微信卡片在这页上）', async () => {
    const { routes } = await import('./routes.tsx')
    const r = routes.find((x) => x.id === 'me-connectors')
    expect((r?.handle as { requires?: { capability?: string[] } } | undefined)?.requires?.capability).toEqual([
      'platform.connector.mine',
      'platform.federation.mine.list',
      'platform.assistant.wechat.get',
    ])
  }, 15_000)
})

describe('对话里的连接器卡片（ADR-401～404）', () => {
  it('需要连接 / 重新授权的问题', () => {
    expect(
      connectQuestionOf({
        id: 'connect_dingtalk',
        text: 'x',
        kind: 'connector_connect',
        connector: 'dingtalk',
        connectorTitle: '钉钉',
      }),
    ).toEqual({ name: 'dingtalk', title: '钉钉', reauth: false })
    expect(
      connectQuestionOf({
        id: 'connect_lark',
        text: 'x',
        kind: 'connector_reauth',
        connector: 'lark',
        connectorTitle: '飞书',
      }),
    ).toEqual({ name: 'lark', title: '飞书', reauth: true })
    expect(connectQuestionOf({ id: 'q1', text: 'x' })).toBeUndefined()
    expect(connectQuestionOf({ id: 'connect_x', text: 'x', kind: 'connector_connect' })).toBeUndefined()
  })

  it('回答摘要 → 折叠状态', () => {
    expect(connectDoneKey(CONNECT_ANSWER.done)).toBe('connected')
    expect(connectDoneKey(CONNECT_ANSWER.skip)).toBe('skipped')
    expect(connectDoneKey('')).toBe('answered')
  })

  it('步骤提示：公司没开通 / 你关掉了 / 微信里需要授权 / 自定义连接过期；同一连接器只提示一次', () => {
    const n = connectorStepNotices([
      { connector: { name: 'dingtalk', title: '钉钉', status: 'not_enabled' } },
      { connector: { name: 'dingtalk', title: '钉钉', status: 'not_enabled' } },
      { connector: { name: 'lark', title: '飞书', status: 'off' } },
      { connector: { name: 'wecom', title: '企业微信', status: 'not_connected', wechat: true } },
      { connector: { name: 'lark2', title: '飞书', status: 'available' } },
      {
        reauth: {
          kind: 'mcp',
          connectionId: 'c1',
          connection: '我的 Notion',
          url: '/me/mcp-connections?reauthorize=c1',
        },
      },
    ])
    expect(n).toEqual([
      { key: 'c:dingtalk', kind: 'not_enabled', title: '钉钉' },
      { key: 'c:lark', kind: 'off', title: '飞书' },
      { key: 'c:wecom', kind: 'wechat', title: '企业微信' },
      { key: 'r:c1', kind: 'reauth', title: '我的 Notion', url: '/me/mcp-connections?reauthorize=c1' },
    ])
  })

  it('组织没开通的错误', () => {
    expect(
      isOrgDisabledError(
        new ApiError(403, {
          code: 'forbidden',
          message: 'x',
          retryable: false,
          details: { reason: 'connector_org_disabled' },
        }),
      ),
    ).toBe(true)
    expect(isOrgDisabledError(new ApiError(403, { code: 'forbidden', message: 'x', retryable: false }))).toBe(false)
    expect(isOrgDisabledError(new Error('x'))).toBe(false)
    expect(isAuthFinal('org_disabled')).toBe(true)
  })
})

describe('企业应用编辑弹窗标题（r7 走查：原来是"飞书 · 去配置"）', () => {
  it('未配置说"配置飞书"，已配置说"修改飞书的凭据"', () => {
    const t = ((k: string, o?: Record<string, unknown>) => `${k}:${String(o?.title)}`) as never
    expect(appEditTitle(t, { title: '飞书', configured: false })).toBe('integrationsPage.app.configureTitle:飞书')
    expect(appEditTitle(t, { title: '飞书', configured: true })).toBe('integrationsPage.app.editTitle:飞书')
  })
})

describe('登录方式页里的飞书 / 钉钉 / 企业微信（ADR-422，用户追加 3）', () => {
  const app = (over: Partial<EnterpriseApp> = {}): EnterpriseApp => ({
    kind: 'feishu',
    title: '飞书',
    configured: true,
    idpId: 'idp-1',
    appId: 'cli_x',
    hasSecret: true,
    uses: [
      { key: 'login', label: '扫码登录', state: 'off', detail: '' },
      { key: 'directory', label: '通讯录同步', state: 'on', detail: '' },
      { key: 'notify', label: '消息通知', state: 'na', detail: '' },
      { key: 'connector', label: '员工连接器', state: 'off', detail: '' },
      { key: 'bot', label: '企业机器人', state: 'on', detail: '' },
    ],
    ...over,
  })
  it('开启扫码登录前的提示：回调地址与可信域名（按身份源 ID）', () => {
    expect(loginSetupInfo('https://paas.example.com/', app())).toEqual({
      callback: 'https://paas.example.com/auth/im/idp-1/callback',
      host: 'paas.example.com',
    })
    expect(loginSetupInfo('https://paas.example.com', app({ idpId: null }))).toBeUndefined()
  })
  it('凭据在哪里填：飞书 / 钉钉 / 企业微信去登录方式，智能机器人与服务号去企业机器人', () => {
    expect(APPS_PATH).toBe('/admin/login-methods')
    expect(appCredentialFromLogin('feishu')).toBe(true)
    expect(appCredentialFromLogin('wecom_bot')).toBe(false)
    expect(appCredentialPath('dingtalk')).toBe('/admin/login-methods')
    expect(appCredentialPath('wechat_mp')).toBe('/admin/integrations/bots')
  })
})
