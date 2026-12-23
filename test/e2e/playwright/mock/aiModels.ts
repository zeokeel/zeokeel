// 多模型与渠道（第 21.15 节，ADR-279、ADR-280、ADR-491）的模拟：platform.ai_model.list / save / delete / set_default / routes.set、
// platform.ai_channel.save / delete、按 modelKey 测试连接的 platform.assistant.test，以及模型价目 platform.billing.price.list / set。
// 默认渠道 = 默认模型的接入方式（assistant.*）；其他模型的接入方式一律取所属渠道；密钥只记录是否已设置。
import { type Args, invalid, type MockBackend, notFound } from './backend.ts'

export interface AiModelMock {
  key: string
  title: string
  provider: string
  baseUrl: string
  model: string
  maxOutputTokens: number | null
  apiKey: string
  /** 支持读图（ADR-430）；null / 省略 = 按协议与型号推断。 */
  vision?: boolean | null
  /** 所属渠道（ADR-491）；省略 = 默认渠道。默认模型的 provider / baseUrl / apiKey 即默认渠道。 */
  channelKey?: string
  /** 模型参数（ADR-520）；null / 省略 = 无。 */
  params?: Record<string, unknown> | null
}

/** 非默认渠道（platform.ai_channel）。 */
export interface AiChannelMock {
  key: string
  title: string
  provider: string
  baseUrl: string
  apiKey: string
}

export interface AiPriceMock {
  modelId: string
  inputPerMtok: number
  outputPerMtok: number
  cacheReadPerMtok?: number | null
  cacheWritePerMtok?: number | null
  currency: string
  effectiveFrom: string
  effectiveTo?: string | null
}

/** 与后端 InferAIModelVision 一致的简化规则（模拟用）。 */
function inferVision(provider: string, model: string): boolean {
  if (provider === 'anthropic') return true
  return /gpt-4o|gpt-4\.1|gpt-5|vision|-vl|qvq|omni|gemini|claude|glm-4v|glm-4\.5v|llava|pixtral|internvl/i.test(model)
}

export interface AiModelsState {
  models: AiModelMock[]
  channels: AiChannelMock[]
  /** 价目（platform.billing.price.set 追加）；有生效价目的模型名也算进 priced。 */
  prices: AiPriceMock[]
  routes: Record<string, string>
  lightAuto: boolean
  /** 有生效价目的模型名。 */
  priced: Set<string>
  /** 每次测试的输入（不含密钥明文的断言用）。 */
  tests: Args[]
}

const PURPOSES = ['personal', 'data', 'build', 'routine', 'light'] as const

export function installAiModels(b: MockBackend, init: Partial<AiModelsState> = {}): AiModelsState {
  const st: AiModelsState = {
    models: init.models ?? [
      {
        key: 'default',
        title: '',
        provider: 'openai_compatible',
        baseUrl: 'https://llm.example.com/v1',
        model: 'qwen-max',
        maxOutputTokens: null,
        apiKey: 'sk-default',
      },
    ],
    channels: init.channels ?? [],
    prices: init.prices ?? [],
    routes: init.routes ?? {},
    lightAuto: init.lightAuto ?? false,
    priced: init.priced ?? new Set(['qwen-max']),
    tests: [],
  }
  let seq = 0
  let chSeq = 0
  const chOf = (m: AiModelMock) => m.channelKey ?? 'default'
  const defaultModel = () => st.models.find((m) => m.key === 'default')
  /** 模型的接入方式：默认渠道取默认模型的，其他取渠道的。 */
  const conn = (m: AiModelMock) => {
    const key = chOf(m)
    if (key === 'default') {
      const d = defaultModel()
      return { provider: d?.provider ?? '', baseUrl: d?.baseUrl ?? '', apiKey: d?.apiKey ?? '' }
    }
    const c = st.channels.find((x) => x.key === key)
    return { provider: c?.provider ?? '', baseUrl: c?.baseUrl ?? '', apiKey: c?.apiKey ?? '' }
  }
  const isPriced = (model: string) => st.priced.has(model) || st.prices.some((p) => p.modelId === model && !p.effectiveTo)
  const usedFor = (key: string, isDefault: boolean) =>
    PURPOSES.filter((p) => {
      const r = st.routes[p]
      if (r) return r === key
      if (p === 'light' && st.lightAuto) {
        // 模拟里 "最便宜" 取第一个已定价的非默认模型
        const cheapest = st.models.find((m) => m.key !== 'default' && isPriced(m.model))
        if (cheapest) return cheapest.key === key
      }
      return isDefault
    })
  const view = (m: AiModelMock) => {
    const c = conn(m)
    return {
      key: m.key,
      title: m.title,
      provider: c.provider,
      baseUrl: c.baseUrl,
      model: m.model,
      maxOutputTokens: m.maxOutputTokens,
      apiKeySet: c.apiKey !== '',
      isDefault: m.key === 'default',
      configured: !!(c.provider && c.baseUrl && m.model && c.apiKey),
      priced: isPriced(m.model),
      usedFor: usedFor(m.key, m.key === 'default'),
      vision: typeof m.vision === 'boolean' ? m.vision : inferVision(c.provider, m.model),
      visionAuto: typeof m.vision !== 'boolean',
      channelKey: chOf(m),
      params: m.params ?? null,
    }
  }
  const channelView = (c: AiChannelMock) => ({
    key: c.key,
    title: c.title,
    provider: c.provider,
    baseUrl: c.baseUrl,
    apiKeySet: c.apiKey !== '',
    isDefault: false,
    models: st.models.filter((m) => chOf(m) === c.key).length,
  })
  const channels = () => {
    const d = defaultModel()
    return [
      {
        key: 'default',
        title: '',
        provider: d?.provider ?? '',
        baseUrl: d?.baseUrl ?? '',
        apiKeySet: !!d?.apiKey,
        isDefault: true,
        models: st.models.filter((m) => chOf(m) === 'default').length,
      },
      ...st.channels.map(channelView),
    ]
  }
  const list = () => ({
    models: st.models.map(view),
    channels: channels(),
    routes: { ...st.routes },
    lightAuto: st.lightAuto,
    purposes: [...PURPOSES],
  })
  const admin = { allowed: (u: { role: string }) => u.role === 'admin' }
  b.on('platform.ai_model.list', { ...admin, handler: list })
  b.on('platform.ai_model.save', {
    ...admin,
    handler: (a) => {
      const key = typeof a.key === 'string' ? a.key : ''
      if (key === 'default')
        throw invalid('默认模型请在上方修改', [{ field: 'key', reason: 'invalid', message: '默认模型请在上方修改' }])
      const fields = {
        title: String(a.title ?? ''),
        model: String(a.model ?? ''),
        maxOutputTokens: typeof a.maxOutputTokens === 'number' ? a.maxOutputTokens : null,
        ...('vision' in a ? { vision: typeof a.vision === 'boolean' ? a.vision : null } : {}),
        // 模型参数（ADR-520）：省略 = 不变，null / {} = 清除
        ...('params' in a
          ? {
              params:
                a.params && typeof a.params === 'object' && Object.keys(a.params).length > 0
                  ? (a.params as Record<string, unknown>)
                  : null,
            }
          : {}),
      }
      let channelKey = typeof a.channelKey === 'string' ? a.channelKey : ''
      if (channelKey && channelKey !== 'default' && !st.channels.some((c) => c.key === channelKey)) {
        throw invalid('所选渠道不存在或已删除', [
          { field: 'channelKey', reason: 'not_found', message: '所选渠道不存在或已删除' },
        ])
      }
      if (key) {
        const m = st.models.find((x) => x.key === key)
        if (!m) throw notFound('模型不存在')
        Object.assign(m, fields)
        if (channelKey) m.channelKey = channelKey
        return view(m)
      }
      if (!channelKey) {
        // 旧调用：按 provider / baseUrl / apiKey 自动建渠道
        if (typeof a.apiKey !== 'string' || !a.apiKey) {
          throw invalid('请填写 API Key', [{ field: 'apiKey', reason: 'required', message: '请填写 API Key' }])
        }
        chSeq += 1
        channelKey = `c0000000${chSeq}`
        st.channels.push({
          key: channelKey,
          title: '',
          provider: String(a.provider ?? ''),
          baseUrl: String(a.baseUrl ?? ''),
          apiKey: a.apiKey,
        })
      }
      seq += 1
      const m: AiModelMock = { key: `m0000000${seq}`, provider: '', baseUrl: '', apiKey: '', ...fields, channelKey }
      st.models.push(m)
      return view(m)
    },
  })
  b.on('platform.ai_model.delete', {
    ...admin,
    handler: (a) => {
      const key = String(a.key ?? '')
      if (key === 'default') throw invalid('不能删除默认模型', [])
      st.models = st.models.filter((m) => m.key !== key)
      for (const [p, k] of Object.entries(st.routes)) if (k === key) delete st.routes[p]
      return { key }
    },
  })
  b.on('platform.ai_model.set_default', {
    ...admin,
    handler: (a) => {
      const key = String(a.key ?? '')
      const m = st.models.find((x) => x.key === key)
      const d = st.models.find((x) => x.key === 'default')
      if (!m || !d) throw notFound('模型不存在')
      // 交换两份模型配置，key 跟着模型走（与后端一致）；选中模型在其他渠道时，默认渠道换成那个渠道的接入方式，
      // 原默认渠道另存为新渠道、原来在默认渠道下的模型随之移过去，选中模型原来的渠道删除（ADR-491）
      const from = chOf(m)
      const pick = (x: AiModelMock) => ({
        title: x.title,
        model: x.model,
        maxOutputTokens: x.maxOutputTokens,
        vision: x.vision ?? null,
      })
      const mf = pick(m)
      const df = pick(d)
      Object.assign(d, mf)
      Object.assign(m, df)
      if (from !== 'default') {
        const c = st.channels.find((x) => x.key === from)
        if (c) {
          chSeq += 1
          const moved = `c0000000${chSeq}`
          st.channels.push({ key: moved, title: '', provider: d.provider, baseUrl: d.baseUrl, apiKey: d.apiKey })
          for (const x of st.models) if (x.key !== 'default' && chOf(x) === 'default') x.channelKey = moved
          d.provider = c.provider
          d.baseUrl = c.baseUrl
          d.apiKey = c.apiKey
          m.channelKey = moved
          for (const x of st.models) if (chOf(x) === from) x.channelKey = 'default'
          st.channels = st.channels.filter((x) => x.key !== from)
        }
      }
      for (const [p, k] of Object.entries(st.routes)) if (k === key) delete st.routes[p]
      return { key: 'default' }
    },
  })
  b.on('platform.ai_model.routes.set', {
    ...admin,
    handler: (a) => {
      const routes = (a.routes ?? {}) as Record<string, string>
      st.routes = {}
      for (const [p, k] of Object.entries(routes)) if (k && k !== 'default') st.routes[p] = k
      if (typeof a.lightAuto === 'boolean') st.lightAuto = a.lightAuto
      return list()
    },
  })
  b.on('platform.ai_channel.save', {
    ...admin,
    handler: (a) => {
      const key = typeof a.key === 'string' ? a.key : ''
      if (key === 'default')
        throw invalid('默认渠道请在默认模型的接入设置中修改', [
          { field: 'key', reason: 'invalid', message: '默认渠道请在默认模型的接入设置中修改' },
        ])
      const fields = {
        title: String(a.title ?? '').trim(),
        provider: String(a.provider ?? ''),
        baseUrl: String(a.baseUrl ?? '').trim(),
      }
      if (!/^https?:\/\/[^/]+/.test(fields.baseUrl)) {
        throw invalid('服务地址必须是 http(s) 地址', [{ field: 'baseUrl', reason: 'invalid', message: '服务地址必须是 http(s) 地址' }])
      }
      const apiKey = typeof a.apiKey === 'string' ? a.apiKey.trim() : ''
      if (key) {
        const c = st.channels.find((x) => x.key === key)
        if (!c) throw notFound('渠道不存在或已删除')
        Object.assign(c, fields)
        if (apiKey) c.apiKey = apiKey
        return channelView(c)
      }
      if (!apiKey) {
        throw invalid('新增渠道需要填写 API Key', [
          { field: 'apiKey', reason: 'required', message: '新增渠道需要填写 API Key' },
        ])
      }
      chSeq += 1
      const c: AiChannelMock = { key: `c0000000${chSeq}`, ...fields, apiKey }
      st.channels.push(c)
      return channelView(c)
    },
  })
  b.on('platform.ai_channel.delete', {
    ...admin,
    handler: (a) => {
      const key = String(a.key ?? '')
      if (key === 'default') throw invalid('默认渠道不能删除', [{ field: 'key', reason: 'invalid', message: '默认渠道不能删除' }])
      const n = st.models.filter((m) => chOf(m) === key).length
      if (n > 0) {
        const msg = `渠道下还有 ${n} 个模型，请先删除这些模型`
        throw invalid(msg, [{ field: 'key', reason: 'invalid', message: msg }])
      }
      if (!st.channels.some((c) => c.key === key)) throw notFound('渠道不存在或已删除')
      st.channels = st.channels.filter((c) => c.key !== key)
      return { key }
    },
  })
  b.on('platform.billing.price.list', { ...admin, handler: () => ({ items: st.prices.map((p) => ({ ...p })) }) })
  b.on('platform.billing.price.set', {
    ...admin,
    handler: (a) => {
      const modelId = String(a.modelId ?? '')
      const now = new Date().toISOString()
      for (const p of st.prices) if (p.modelId === modelId && !p.effectiveTo) p.effectiveTo = now
      const p: AiPriceMock = {
        modelId,
        inputPerMtok: Number(a.inputPerMtok),
        outputPerMtok: Number(a.outputPerMtok),
        cacheReadPerMtok: typeof a.cacheReadPerMtok === 'number' ? a.cacheReadPerMtok : null,
        cacheWritePerMtok: typeof a.cacheWritePerMtok === 'number' ? a.cacheWritePerMtok : null,
        currency: String(a.currency ?? 'CNY'),
        effectiveFrom: now,
        effectiveTo: null,
      }
      st.prices.push(p)
      return p
    },
  })
  b.on('platform.assistant.test', {
    ...admin,
    handler: (a) => {
      st.tests.push(a)
      const key = typeof a.modelKey === 'string' ? a.modelKey : 'default'
      const m = st.models.find((x) => x.key === key)
      const model = typeof a.model === 'string' && a.model ? a.model : m?.model
      if (String(a.baseUrl ?? (m ? conn(m).baseUrl : '')).includes('down')) {
        return { ok: false, error: { code: 'unreachable', message: '连不上模型服务，请检查服务地址' } }
      }
      return { ok: true, latencyMs: 420, model, reply: '你好', streamTimeoutMs: 600_000 }
    },
  })
  return st
}
