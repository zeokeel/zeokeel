// 多模型（第 21.15 节，ADR-279、ADR-280）的模拟：platform.ai_model.list / save / delete / set_default / routes.set，
// 以及按 modelKey 测试连接的 platform.assistant.test。默认模型来自 assistant.* 设置；密钥只记录是否已设置。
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
}

/** 与后端 InferAIModelVision 一致的简化规则（模拟用）。 */
function inferVision(provider: string, model: string): boolean {
  if (provider === 'anthropic') return true
  return /gpt-4o|gpt-4\.1|gpt-5|vision|-vl|qvq|omni|gemini|claude|glm-4v|glm-4\.5v|llava|pixtral|internvl/i.test(model)
}

export interface AiModelsState {
  models: AiModelMock[]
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
    routes: init.routes ?? {},
    lightAuto: init.lightAuto ?? false,
    priced: init.priced ?? new Set(['qwen-max']),
    tests: [],
  }
  let seq = 0
  const usedFor = (key: string, isDefault: boolean) =>
    PURPOSES.filter((p) => {
      const r = st.routes[p]
      if (r) return r === key
      if (p === 'light' && st.lightAuto) {
        // 模拟里 "最便宜" 取第一个已定价的非默认模型
        const cheapest = st.models.find((m) => m.key !== 'default' && st.priced.has(m.model))
        if (cheapest) return cheapest.key === key
      }
      return isDefault
    })
  const view = (m: AiModelMock) => ({
    key: m.key,
    title: m.title,
    provider: m.provider,
    baseUrl: m.baseUrl,
    model: m.model,
    maxOutputTokens: m.maxOutputTokens,
    apiKeySet: m.apiKey !== '',
    isDefault: m.key === 'default',
    configured: !!(m.provider && m.baseUrl && m.model && m.apiKey),
    priced: st.priced.has(m.model),
    usedFor: usedFor(m.key, m.key === 'default'),
    vision: typeof m.vision === 'boolean' ? m.vision : inferVision(m.provider, m.model),
    visionAuto: typeof m.vision !== 'boolean',
  })
  const list = () => ({
    models: st.models.map(view),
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
        provider: String(a.provider ?? ''),
        baseUrl: String(a.baseUrl ?? ''),
        model: String(a.model ?? ''),
        maxOutputTokens: typeof a.maxOutputTokens === 'number' ? a.maxOutputTokens : null,
        ...('vision' in a ? { vision: typeof a.vision === 'boolean' ? a.vision : null } : {}),
      }
      if (key) {
        const m = st.models.find((x) => x.key === key)
        if (!m) throw notFound('模型不存在')
        Object.assign(m, fields)
        if (typeof a.apiKey === 'string' && a.apiKey) m.apiKey = a.apiKey
        return view(m)
      }
      if (typeof a.apiKey !== 'string' || !a.apiKey) {
        throw invalid('请填写 API Key', [{ field: 'apiKey', reason: 'required', message: '请填写 API Key' }])
      }
      seq += 1
      const m: AiModelMock = { key: `m0000000${seq}`, ...fields, apiKey: a.apiKey }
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
      // 交换两份配置，key 跟着模型走（与后端一致）
      const { key: _k1, ...mf } = m
      const { key: _k2, ...df } = d
      Object.assign(d, mf)
      Object.assign(m, df)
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
  b.on('platform.assistant.test', {
    ...admin,
    handler: (a) => {
      st.tests.push(a)
      const key = typeof a.modelKey === 'string' ? a.modelKey : 'default'
      const m = st.models.find((x) => x.key === key)
      const model = typeof a.model === 'string' && a.model ? a.model : m?.model
      if (String(a.baseUrl ?? m?.baseUrl ?? '').includes('down')) {
        return { ok: false, error: { code: 'unreachable', message: '连不上模型服务，请检查服务地址' } }
      }
      return { ok: true, latencyMs: 420, model, reply: '你好', streamTimeoutMs: 600_000 }
    },
  })
  return st
}
