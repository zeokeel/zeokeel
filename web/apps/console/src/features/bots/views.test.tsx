import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { BOT_LIST_KEY, type BotDetail, botKey, createApiClient, KB_LIST_KEY } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { Form } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { BotBasicFields, ChannelsPanel, KbNotice, TrialChat } from './BotParts.tsx'
import { BotsPage } from './BotsPage.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function wrap(node: ReactNode, data: Array<[readonly unknown[], unknown]> = []) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  for (const [k, v] of data) qc.setQueryData(k, v)
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}

const detail: BotDetail = {
  bot: {
    id: 'b1',
    name: '人事小助手',
    avatar: '',
    intro: '',
    greeting: '你好，有考勤问题可以问我',
    persona: '',
    modelKey: '',
    fallbackText: '没查到',
    departmentName: '',
    audience: 'internal',
    enabled: false,
    createdAt: '2026-12-01T00:00:00Z',
    updatedAt: '2026-12-01T00:00:00Z',
  },
  kbs: [],
  channels: [
    {
      id: 'c1',
      kind: 'feishu',
      enabled: true,
      enterpriseAppId: 'f1',
      enterpriseAppName: '飞书',
      config: {},
      secretsSet: [],
      status: 'error',
      lastError: '应用凭据无效',
      updatedAt: '2026-12-01T00:00:00Z',
    },
  ],
  channelKinds: [
    {
      kind: 'feishu',
      title: '飞书',
      summary: '在飞书里私聊或在群里 @ 机器人',
      appKind: 'feishu',
      fields: [],
      steps: ['开启机器人能力'],
      streaming: true,
    },
    {
      kind: 'mp',
      title: '微信服务号',
      summary: '关注服务号后提问',
      appKind: 'wechat_mp',
      fields: [{ key: 'token', label: '令牌', secret: true, required: true }],
      steps: [],
      streaming: false,
    },
  ],
  enterpriseApps: [
    { kind: 'feishu', id: 'f1', name: '飞书', configured: true, enabled: true },
    { kind: 'wechat_mp', name: '微信服务号', configured: false, enabled: false },
  ],
  models: [{ key: '', title: '平台默认模型', model: 'm' }],
}

describe('企业机器人页面（第 23 章 5.7.5）', () => {
  it('列表为空：说明用途并给出新建入口', async () => {
    const html = await renderHtml(wrap(<BotsPage />, [[BOT_LIST_KEY, { items: [] }]]))
    expect(html).toContain('还没有企业机器人')
    expect(html).toContain('data-action="bot-create"')
  })

  it('列表：显示渠道与待处理问题', async () => {
    const item = {
      ...detail.bot,
      enabled: true,
      kbs: 2,
      channels: [{ kind: 'web', enabled: true, status: 'connected' }],
      questions7d: 12,
      unanswered7d: 3,
      openGaps: 3,
    }
    const html = await renderHtml(wrap(<BotsPage />, [[BOT_LIST_KEY, { items: [item] }]]))
    expect(html).toContain('人事小助手')
    expect(html).toContain('网页')
    expect(html).toContain('其中 3 个没答上来')
  })

  it('绑定知识库的提示：内部机器人提示可见范围；面向外部再提醒一次', async () => {
    const internal = await renderHtml(wrap(<KbNotice audience="internal" count={1} />))
    expect(internal).toContain('这些内容对所有能找到这个机器人的人可见')
    expect(internal).not.toContain('bot-kb-external')
    const external = await renderHtml(wrap(<KbNotice audience="external" count={1} />))
    expect(external).toContain('bot-kb-external')
  })

  it('渠道：长连接渠道显示连接状态组件；服务号的凭据在渠道里填写（用户追加 3）', async () => {
    const html = await renderHtml(
      wrap(<ChannelsPanel detail={detail} />, [[KB_LIST_KEY, { items: [], canCreate: true }]]),
    )
    // 钉钉 / 飞书 / 企业微信的连接状态由渠道层组件显示（r7channel）
    expect(html).toContain('data-zk="bot-channel-connection"')
    // 飞书用登录方式里的应用凭据：说明来源
    expect(html).toContain('使用飞书登录的应用凭据')
    // 服务号：渠道里直接填 AppID / AppSecret，不再跳到别的页面
    expect(html).toMatch(/data-zk="bot-channel-cred"[^>]*data-kind="wechat_mp"/)
    expect(html).toContain('AppSecret')
    expect(html).toContain('data-action="bot-channel-cred-save"')
    expect(html).not.toContain('/admin/enterprise-apps')
  })
  it('飞书没有可用的应用：说明用的是登录方式里的凭据，并给出 "去登录方式配置"', async () => {
    const noFeishu = { ...detail, enterpriseApps: [] } as unknown as BotDetail
    const html = await renderHtml(
      wrap(<ChannelsPanel detail={noFeishu} />, [[KB_LIST_KEY, { items: [], canCreate: true }]]),
    )
    expect(html).toContain('使用飞书登录的应用凭据，还没有配置')
    expect(html).toContain('去登录方式配置')
    expect(html).toContain('href="/admin/login-methods"')
  })

  it('网页嵌入没有"对方后台"：说明标题写"怎么用"（r7 走查）', async () => {
    const withWeb = {
      ...detail,
      channelKinds: [
        { kind: 'web', title: '网页嵌入', summary: '', fields: [], steps: ['启用后生成链接'], streaming: true },
        ...detail.channelKinds,
      ],
    } as unknown as BotDetail
    const html = await renderHtml(
      wrap(<ChannelsPanel detail={withWeb} />, [[KB_LIST_KEY, { items: [], canCreate: true }]]),
    )
    expect(html).toContain('怎么用')
  })

  it('面向谁的说明不再自相矛盾（原来是"不透露公司内部信息以外的内容"）', async () => {
    const html = await renderHtml(
      wrap(
        <Form>
          <BotBasicFields models={[]} />
        </Form>,
      ),
    )
    expect(html).not.toContain('以外的内容')
    expect(html).toContain('只依据绑定的知识库')
  })

  it('试用：未启用与未绑定知识库时提示；显示开场白', async () => {
    const html = await renderHtml(wrap(<TrialChat detail={detail} />, [[botKey('b1'), detail]]))
    expect(html).toContain('机器人还没有启用')
    expect(html).toContain('还没有绑定知识库')
    expect(html).toContain('你好，有考勤问题可以问我')
  })
})
