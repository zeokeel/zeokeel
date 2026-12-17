// 企业机器人（第 23 章 6.2、5.7.5，ADR-391～396）的模拟能力。结构按后端 internal/platform/bot*.go：
// 只有平台管理员能管理机器人；知识库管理员能看到并处理绑定了自己库的机器人没答上来的问题（按 kbId 查询）。
// 试用（platform.bot.trial）以 SSE 流式返回：在绑定库的页面里按标题 / 正文包含问题关键字查找，找到则引用该页，否则回复提示语。
import type { BrowserContext } from '@playwright/test'
import {
  ApiFailure,
  type Args,
  type CallCtx,
  forbidden,
  invalid,
  type MockBackend,
  newId,
  notFound,
} from './backend.ts'
import type { KBMock } from './kb.ts'

export interface MockBot {
  id: string
  name: string
  avatar: string
  intro: string
  greeting: string
  persona: string
  modelKey: string
  fallbackText: string
  departmentId?: string
  audience: 'internal' | 'external'
  enabled: boolean
  kbIds: string[]
  channels: Array<{
    id: string
    kind: string
    enabled: boolean
    enterpriseAppId?: string
    config: Record<string, string>
    secretsSet: string[]
    status: 'off' | 'pending' | 'connected' | 'error'
    lastError: string
    updatedAt: string
  }>
  createdAt: string
  updatedAt: string
}

export interface MockBotMessage {
  id: string
  conversationId: string
  botId: string
  channel: string
  role: 'user' | 'assistant'
  content: string
  question: string
  citations: Array<{ kbId: string; kbName: string; path: string; title: string; link: string }>
  answered: boolean
  error: string
  feedback: -1 | 0 | 1
  gapStatus: '' | 'open' | 'converted' | 'ignored'
  gapKbId?: string
  createdAt: string
}

export interface BotsMock {
  bots: MockBot[]
  conversations: Array<{ id: string; botId: string; channel: string; peer: string; createdAt: string; lastAt: string }>
  messages: MockBotMessage[]
  /** 服务号凭据是否已在企业应用页填写。 */
  mpConfigured: boolean
  /** 网页嵌入的访问密钥（机器人 ID → 密钥；r7embed，第 23.6.3.2 节）。 */
  embedKeys: Record<string, string>
  /** 平台对外地址（server.public_url）；为空表示没有设置。 */
  publicUrl: string
}

const now = () => new Date().toISOString()
const embedKey = () => Array.from({ length: 32 }, () => 'abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789'[Math.floor(Math.random() * 56)]).join('')

const CHANNEL_KINDS = [
  {
    kind: 'wecom',
    title: '企业微信',
    summary: '员工在企业微信里私聊或在群里 @ 机器人提问',
    appKind: 'wecom_bot',
    fields: [],
    steps: ['在企业微信管理后台创建智能机器人，选择「长连接」接收消息', '把机器人加入需要的群'],
    streaming: true,
  },
  {
    kind: 'feishu',
    title: '飞书',
    summary: '员工在飞书里私聊或在群里 @ 机器人提问',
    appKind: 'feishu',
    fields: [],
    steps: ['在飞书开放平台为应用开启「机器人」能力', '事件订阅选择「长连接」并添加「接收消息」事件'],
    streaming: true,
  },
  {
    kind: 'dingtalk',
    title: '钉钉',
    summary: '员工在钉钉里私聊或在群里 @ 机器人提问',
    appKind: 'dingtalk',
    fields: [{ key: 'robotCode', label: '机器人编码', placeholder: '不填则使用应用的 AppKey' }],
    steps: ['在钉钉开放平台为应用添加机器人，消息接收模式选择 Stream 模式'],
    streaming: true,
  },
  {
    kind: 'web',
    title: '网页',
    summary: '把一段代码放到公司网站上，访客点右下角的按钮提问',
    fields: [],
    steps: ['开启后在「网页嵌入」里复制代码'],
    streaming: true,
  },
  {
    kind: 'mp',
    title: '微信服务号',
    summary: '客户关注服务号后直接发消息提问',
    appKind: 'wechat_mp',
    fields: [
      { key: 'token', label: '令牌（Token）', secret: true, required: true },
      { key: 'aesKey', label: '消息加解密密钥', secret: true },
    ],
    steps: ['在公众平台「设置与开发 → 基本配置」填写服务器地址与令牌'],
    streaming: false,
    publicUrl: true,
  },
]

export function installBots(b: MockBackend, kb: KBMock, context?: BrowserContext): BotsMock {
  const m: BotsMock = { bots: [], conversations: [], messages: [], mpConfigured: false, embedKeys: {}, publicUrl: '' }
  const isPA = (ctx: CallCtx) => ctx.user.role === 'admin'
  const admin = (ctx: CallCtx) => {
    if (!isPA(ctx)) throw forbidden('只有平台管理员可以管理企业机器人')
  }
  const find = (id: unknown) => {
    const bot = m.bots.find((x) => x.id === id)
    if (!bot) throw notFound('机器人不存在')
    return bot
  }
  const kbName = (id: string) => kb.kbs.find((k) => k.id === id)?.name ?? ''
  const view = (bot: MockBot) => {
    const { kbIds: _k, channels: _c, ...rest } = bot
    return { ...rest, departmentName: bot.departmentId ? '总部' : '' }
  }
  const isAdminOf = (ctx: CallCtx, kbId: string) =>
    isPA(ctx) || (kb.kbs.find((k) => k.id === kbId)?.admins.includes(ctx.user.id) ?? false)

  // 知识库详情带上绑定的机器人（库管理员可见）
  const kbGet = b.caps.get('platform.kb.get')
  if (kbGet) {
    b.on('platform.kb.get', {
      ...kbGet,
      handler: (a: Args, ctx: CallCtx) => {
        const d = kbGet.handler(a, ctx) as Record<string, unknown>
        if (!isAdminOf(ctx, String(a.id))) return d
        const bots = m.bots
          .filter((x) => x.kbIds.includes(String(a.id)))
          .map((x) => ({ id: x.id, name: x.name, enabled: x.enabled, audience: x.audience }))
        return { ...d, bots }
      },
    })
  }

  b.on('platform.bot.list', (_a: Args, ctx: CallCtx) => {
    admin(ctx)
    return {
      items: m.bots.map((bot) => {
        const msgs = m.messages.filter((x) => x.botId === bot.id && x.role === 'assistant')
        return {
          ...view(bot),
          kbs: bot.kbIds.length,
          channels: bot.channels.map((c) => ({ kind: c.kind, enabled: c.enabled, status: c.status })),
          questions7d: msgs.length,
          unanswered7d: msgs.filter((x) => !x.answered).length,
          openGaps: msgs.filter((x) => x.gapStatus === 'open').length,
        }
      }),
    }
  })
  // 渠道里填写的应用凭据（用户追加 3）：服务号 AppID / AppSecret、企业微信智能机器人 BotID / Secret
  b.on('platform.enterprise_app.save', (a: Args) => {
    if (a.kind === 'wechat_mp') {
      if (!a.appId) throw invalid('请填写 AppID', [{ field: 'appId', reason: 'required', message: '请填写 AppID' }])
      if (!m.mpConfigured && !a.secret)
        throw invalid('请填写 Secret', [{ field: 'secret', reason: 'required', message: '请填写 Secret' }])
      m.mpConfigured = true
    }
    return { kind: a.kind, configured: true }
  })
  b.on('platform.bot.get', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const bot = find(a.id)
    return {
      bot: view(bot),
      kbs: bot.kbIds.map((id) => ({
        id,
        name: kbName(id),
        description: '',
        pages: kb.kbs.find((k) => k.id === id)?.pages.length ?? 0,
      })),
      channels: bot.channels.map((c) => ({ ...c, enterpriseAppName: '' })),
      channelKinds: CHANNEL_KINDS,
      enterpriseApps: [
        { kind: 'feishu', id: 'idp_feishu', name: '飞书（总部）', configured: true, enabled: true },
        { kind: 'wecom_bot', name: '企业微信智能机器人', configured: true, enabled: true, appId: 'bot-demo' },
        {
          kind: 'wechat_mp',
          name: '微信服务号',
          configured: m.mpConfigured,
          enabled: m.mpConfigured,
          ...(m.mpConfigured ? { appId: 'wx-demo' } : {}),
        },
      ],
      models: [{ key: '', title: '平台默认模型', model: 'mock-model' }],
    }
  })
  const setKbs = (bot: MockBot, ids: unknown) => {
    const list = (ids as string[] | undefined) ?? []
    for (const id of list) if (!kb.kbs.some((k) => k.id === id)) throw invalid('知识库不存在', [])
    bot.kbIds = [...new Set(list)]
  }
  b.on('platform.bot.create', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const name = String(a.name ?? '').trim()
    if (!name) throw invalid('请填写名称', [{ field: 'name', reason: 'required', message: '请填写名称' }])
    if (m.bots.some((x) => x.name.toLowerCase() === name.toLowerCase()))
      throw new ApiFailure(409, 'conflict', `已有名为「${name}」的机器人`)
    const bot: MockBot = {
      id: newId(),
      name,
      avatar: '',
      intro: String(a.intro ?? ''),
      greeting: String(a.greeting ?? ''),
      persona: String(a.persona ?? ''),
      modelKey: String(a.modelKey ?? ''),
      fallbackText: String(a.fallbackText ?? '') || '这个问题我暂时没有查到答案。',
      ...(a.departmentId ? { departmentId: String(a.departmentId) } : {}),
      audience: a.audience === 'external' ? 'external' : 'internal',
      enabled: a.enabled === true,
      kbIds: [],
      channels: [],
      createdAt: now(),
      updatedAt: now(),
    }
    setKbs(bot, a.kbIds)
    m.bots.push(bot)
    return view(bot)
  })
  b.on('platform.bot.update', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const bot = find(a.id)
    for (const k of ['name', 'intro', 'greeting', 'persona', 'modelKey', 'fallbackText', 'audience'] as const) {
      if (a[k] !== undefined) (bot as unknown as Record<string, unknown>)[k] = String(a[k])
    }
    if (a.enabled !== undefined) bot.enabled = a.enabled === true
    if (a.departmentId !== undefined) {
      if (a.departmentId) bot.departmentId = String(a.departmentId)
      else delete bot.departmentId
    }
    if (a.kbIds !== undefined) setKbs(bot, a.kbIds)
    bot.updatedAt = now()
    return view(bot)
  })
  b.on('platform.bot.delete', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const bot = find(a.id)
    m.bots = m.bots.filter((x) => x !== bot)
    return { id: bot.id, deleted: true }
  })
  b.on('platform.bot.channel.save', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const bot = find(a.botId)
    const def = CHANNEL_KINDS.find((k) => k.kind === a.kind)
    if (!def) throw invalid('不支持的渠道', [])
    let ch = bot.channels.find((c) => c.kind === a.kind)
    if (!ch) {
      ch = {
        id: newId(),
        kind: def.kind,
        enabled: false,
        config: {},
        secretsSet: [],
        status: 'off',
        lastError: '',
        updatedAt: now(),
      }
      bot.channels.push(ch)
    }
    if (a.enabled !== undefined) ch.enabled = a.enabled === true
    if (a.config) ch.config = a.config as Record<string, string>
    if (a.enterpriseAppId) ch.enterpriseAppId = String(a.enterpriseAppId)
    for (const k of Object.keys((a.secrets as Record<string, string> | undefined) ?? {}))
      if (!ch.secretsSet.includes(k)) ch.secretsSet.push(k)
    if (ch.enabled && def.appKind === 'wechat_mp' && !m.mpConfigured)
      throw invalid('请先在「集成 → 企业应用」中填写微信服务号的凭据', [])
    ch.status = ch.enabled ? 'pending' : 'off'
    // 网页渠道：首次启用时生成访问密钥，启用即可用（与后端 botWebEnsureTx 一致）
    if (def.kind === 'web') {
      if (ch.enabled && !m.embedKeys[bot.id]) m.embedKeys[bot.id] = embedKey()
      if (ch.enabled) ch.status = 'connected'
    }
    ch.updatedAt = now()
    return { ...ch, enterpriseAppName: '' }
  })

  // 网页嵌入与服务号（r7embed，第 23.6.3.2 节）
  const embedView = (bot: MockBot) => {
    const key = m.embedKeys[bot.id] ?? ''
    const ch = bot.channels.find((c) => c.kind === 'web')
    const path = key ? `/bot/web/${key}` : ''
    const url = key && m.publicUrl ? m.publicUrl + path : ''
    return {
      botId: bot.id,
      channelId: ch?.id ?? null,
      enabled: ch?.enabled ?? false,
      botEnabled: bot.enabled,
      key,
      path,
      url,
      iframe: '',
    }
  }
  b.on('platform.bot.embed.get', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    return embedView(find(a.botId))
  })
  b.on('platform.bot.embed.reset', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const bot = find(a.botId)
    m.embedKeys[bot.id] = embedKey()
    return embedView(bot)
  })
  b.on('platform.bot.mp.get', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const bot = find(a.botId)
    const path = `/bot/mp/${bot.id}`
    if (!m.publicUrl)
      return { botId: bot.id, callbackPath: path, callbackUrl: '', problem: '平台还没有设置对外访问地址（server.public_url），微信服务器找不到平台' }
    const host = new URL(m.publicUrl).hostname
    const internal = /^(10\.|192\.168\.|127\.|172\.(1[6-9]|2\d|3[01])\.)/.test(host) || !host.includes('.')
    return {
      botId: bot.id,
      callbackPath: path,
      callbackUrl: m.publicUrl + path,
      problem: internal ? `平台的对外访问地址 ${host} 是内网地址，微信服务器访问不到` : '',
    }
  })

  // 渠道层（r7channel）的连接状态：模拟有实例在维持连接
  b.on('platform.bot.channel.connection.status', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    return {
      channels: find(a.botId)
        .channels.filter((c) => ['wecom', 'feishu', 'dingtalk'].includes(c.kind))
        .map((c) => ({ id: c.id, kind: c.kind, enabled: c.enabled, status: c.status, lastError: c.lastError, running: c.enabled })),
    }
  })
  b.on('platform.bot.channel.connection.test', () => ({ ok: true, status: 'connected', message: '连接正常' }))

  // 试用：先按普通能力注册（/api/capabilities 可见），流式响应在下面的路由里处理
  const answer = (bot: MockBot, sessionId: string, text: string, user: string) => {
    const peer = `trial:${user}:${sessionId}`
    let conv = m.conversations.find((c) => c.botId === bot.id && c.peer === peer)
    if (!conv) {
      conv = { id: newId(), botId: bot.id, channel: 'trial', peer, createdAt: now(), lastAt: now() }
      m.conversations.push(conv)
    }
    conv.lastAt = now()
    const words = text.replace(/[？?。！!，,\s]/g, '')
    let hit: { kbId: string; path: string; title: string; content: string } | undefined
    for (const id of bot.kbIds) {
      const k = kb.kbs.find((x) => x.id === id)
      for (const p of k?.pages ?? []) {
        if (p.path === 'index') continue
        const key = [...words].filter((ch) => p.title.includes(ch) || p.content.includes(ch)).length
        if (key >= 2 && !hit) hit = { kbId: id, path: p.path, title: p.title, content: p.content }
      }
    }
    m.messages.push({
      id: newId(),
      conversationId: conv.id,
      botId: bot.id,
      channel: 'trial',
      role: 'user',
      content: text,
      question: '',
      citations: [],
      answered: false,
      error: '',
      feedback: 0,
      gapStatus: '',
      createdAt: now(),
    })
    const msg: MockBotMessage = {
      id: newId(),
      conversationId: conv.id,
      botId: bot.id,
      channel: 'trial',
      role: 'assistant',
      content: hit
        ? `根据「${hit.title}」：${hit.content.split('\n').find((l) => l.trim() && !/^[#|]/.test(l)) ?? hit.content}`
        : bot.fallbackText,
      question: text,
      citations: hit
        ? [
            {
              kbId: hit.kbId,
              kbName: kbName(hit.kbId),
              path: hit.path,
              title: hit.title,
              link: `/assistant/knowledge/${hit.kbId}?page=${encodeURIComponent(hit.path)}`,
            },
          ]
        : [],
      answered: Boolean(hit),
      error: '',
      feedback: 0,
      gapStatus: hit ? '' : 'open',
      createdAt: now(),
    }
    m.messages.push(msg)
    return msg
  }
  b.on('platform.bot.trial', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const msg = answer(find(a.botId), String(a.sessionId), String(a.text ?? ''), ctx.user.id)
    return { messageId: msg.id, text: msg.content, citations: msg.citations, answered: msg.answered }
  })
  if (context) {
    void context.route(/\/api\/call\/platform\.bot\.trial$/, async (route) => {
      const user = b.session
      const body = (route.request().postDataJSON() as Args | null) ?? {}
      if (!user || user.role !== 'admin') return route.fallback()
      const bot = m.bots.find((x) => x.id === body.botId)
      if (!bot) return route.fallback()
      const msg = answer(bot, String(body.sessionId), String(body.text ?? ''), user.id)
      b.calls.push({ capability: 'platform.bot.trial', args: body, status: 200, user: user.username, channel: 'ui' })
      const chunks = [...msg.content].reduce<string[]>((acc, ch, i) => {
        if (i % 4 === 0) acc.push(ch)
        else acc[acc.length - 1] += ch
        return acc
      }, [])
      const lines = chunks.map((c) => `event: delta\ndata: ${JSON.stringify({ text: c })}\n\n`)
      lines.push(
        `event: result\ndata: ${JSON.stringify({ messageId: msg.id, text: msg.content, citations: msg.citations, answered: msg.answered })}\n\n`,
      )
      return route.fulfill({ status: 200, contentType: 'text/event-stream', body: lines.join('') })
    })
  }

  b.on('platform.bot.feedback', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const msg = m.messages.find((x) => x.id === a.messageId && x.botId === a.botId && x.role === 'assistant')
    if (!msg) throw notFound('消息不存在')
    msg.feedback = Number(a.value) as -1 | 0 | 1
    if (msg.feedback === -1 && msg.gapStatus === '') msg.gapStatus = 'open'
    if (msg.feedback !== -1 && msg.answered && msg.gapStatus === 'open') msg.gapStatus = ''
    return { messageId: msg.id, value: msg.feedback }
  })
  b.on('platform.bot.conversation.list', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const items = m.conversations
      .filter((c) => c.botId === a.botId && (!a.channel || c.channel === a.channel))
      .map((c) => {
        const msgs = m.messages.filter((x) => x.conversationId === c.id)
        const asks = msgs.filter((x) => x.role === 'assistant')
        return {
          id: c.id,
          channel: c.channel,
          peer: c.channel === 'trial' ? '网页试用' : c.peer,
          isGroup: false,
          createdAt: c.createdAt,
          lastAt: c.lastAt,
          questions: asks.length,
          unanswered: asks.filter((x) => !x.answered).length,
          up: asks.filter((x) => x.feedback === 1).length,
          down: asks.filter((x) => x.feedback === -1).length,
          lastQuestion: asks.at(-1)?.question ?? '',
        }
      })
      .filter((c) => !a.q || c.lastQuestion.includes(String(a.q)))
    return { items, nextBefore: null }
  })
  b.on('platform.bot.conversation.get', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const c = m.conversations.find((x) => x.id === a.id)
    if (!c) throw notFound('对话不存在')
    return {
      conversation: { ...c, peer: c.channel === 'trial' ? '网页试用' : c.peer, isGroup: false },
      messages: m.messages
        .filter((x) => x.conversationId === c.id)
        .map((x) =>
          x.role === 'user'
            ? { id: x.id, role: x.role, content: x.content, createdAt: x.createdAt }
            : {
                id: x.id,
                role: x.role,
                content: x.content,
                createdAt: x.createdAt,
                citations: x.citations,
                answered: x.answered,
                error: x.error,
                feedback: x.feedback,
                gapStatus: x.gapStatus,
                inputTokens: 320,
                outputTokens: 80,
                cost: '0.002',
                latencyMs: 900,
              },
        ),
    }
  })
  const gapView = (x: MockBotMessage) => {
    const bot = m.bots.find((y) => y.id === x.botId)
    return {
      id: x.id,
      botId: x.botId,
      botName: bot?.name ?? '',
      question: x.question,
      answer: x.content,
      channel: x.channel,
      reason: x.error ? 'error' : x.answered ? 'disliked' : 'unanswered',
      status: x.gapStatus,
      conversationId: x.conversationId,
      createdAt: x.createdAt,
      ...(x.gapKbId ? { kbId: x.gapKbId, kbName: kbName(x.gapKbId) } : {}),
    }
  }
  b.on('platform.bot.gap.list', (a: Args, ctx: CallCtx) => {
    const status = String(a.status ?? 'open')
    let bots: string[]
    if (a.kbId) {
      if (!isAdminOf(ctx, String(a.kbId))) throw notFound('知识库不存在或你没有查看权限')
      bots = m.bots.filter((x) => x.kbIds.includes(String(a.kbId))).map((x) => x.id)
    } else {
      admin(ctx)
      bots = [String(a.botId)]
    }
    return {
      items: m.messages
        .filter((x) => x.role === 'assistant' && bots.includes(x.botId) && x.gapStatus === status)
        .reverse()
        .map(gapView),
    }
  })
  b.on('platform.bot.gap.convert', (a: Args, ctx: CallCtx) => {
    const msg = m.messages.find((x) => x.id === a.id)
    if (!msg) throw notFound('问题不存在')
    const kbId = String(a.kbId)
    if (!isAdminOf(ctx, kbId)) throw forbidden('只有这个知识库的管理员可以补充')
    if (!m.bots.find((x) => x.id === msg.botId)?.kbIds.includes(kbId)) throw invalid('机器人没有绑定这个知识库', [])
    if (msg.gapStatus !== 'open') throw new ApiFailure(409, 'conflict', '这个问题已经处理过了')
    const imp = b.caps.get('platform.kb.source.import')
    const src = imp?.handler({ kbId, title: a.title, text: a.text }, ctx) as { id: string }
    msg.gapStatus = 'converted'
    msg.gapKbId = kbId
    return { id: msg.id, sourceId: src.id }
  })
  b.on('platform.bot.gap.ignore', (a: Args, ctx: CallCtx) => {
    const msg = m.messages.find((x) => x.id === a.id)
    if (!msg) throw notFound('问题不存在')
    const bot = m.bots.find((x) => x.id === msg.botId)
    if (!isPA(ctx) && !bot?.kbIds.some((id) => isAdminOf(ctx, id))) throw forbidden()
    msg.gapStatus = 'ignored'
    return { id: msg.id, status: 'ignored' }
  })
  b.on('platform.bot.stats', (a: Args, ctx: CallCtx) => {
    admin(ctx)
    const n = Number(a.days) === 30 ? 30 : 7
    const msgs = m.messages.filter((x) => x.botId === a.botId && x.role === 'assistant')
    const today = new Date().toISOString().slice(0, 10)
    const days = Array.from({ length: n }, (_, i) => {
      const d = new Date(Date.now() - (n - 1 - i) * 86400000).toISOString().slice(0, 10)
      const of = d === today ? msgs : []
      const answered = of.filter((x) => x.answered).length
      return {
        day: d,
        questions: of.length,
        answered,
        unanswered: of.length - answered,
        up: of.filter((x) => x.feedback === 1).length,
        down: of.filter((x) => x.feedback === -1).length,
        modelCalls: of.length * 2,
        inputTokens: of.length * 320,
        outputTokens: of.length * 80,
        cost: (of.length * 0.002).toFixed(6),
      }
    })
    const sum = (
      k: 'questions' | 'answered' | 'unanswered' | 'up' | 'down' | 'modelCalls' | 'inputTokens' | 'outputTokens',
    ) => days.reduce((s, d) => s + d[k], 0)
    return {
      days,
      totals: {
        questions: sum('questions'),
        answered: sum('answered'),
        unanswered: sum('unanswered'),
        up: sum('up'),
        down: sum('down'),
        modelCalls: sum('modelCalls'),
        inputTokens: sum('inputTokens'),
        outputTokens: sum('outputTokens'),
        cost: (msgs.length * 0.002).toFixed(6),
      },
    }
  })
  return m
}
