// 控制台 "AI 模型" 页（/admin/ai，第 14.2.1 节）的表单逻辑：从平台设置还原表单、校验（与后端 validateAssistantSetting 一致）、
// 只提交有变化的项（platform.settings.update 的批量形式）、测试连接的参数。密钥永不回显：表单中只有 "是否替换" 与新输入的值。
import {
  type AssistantProvider,
  type AssistantSystemStatus,
  type AssistantTestInput,
  httpUrl,
  inferModelVision,
  type SettingsBatchUpdateInput,
} from '@zeokeel/api-client'

export const PROVIDERS: readonly AssistantProvider[] = ['openai_compatible', 'openai_responses', 'anthropic']

/** 自动修复轮数的默认值与上限（第 14.3.2 节）。 */
export const DEFAULT_FIX_ROUNDS = 3
export const MAX_FIX_ROUNDS = 5

/** 单次输出上限（assistant.max_output_tokens）的默认值与范围（第 14.2 节）。 */
export const DEFAULT_OUTPUT_TOKENS = 16000
export const MIN_OUTPUT_TOKENS = 1024
export const MAX_OUTPUT_TOKENS = 131072

/** 上下文长度（token，ADR-465）：默认 128000，范围 8000–2000000（与后端一致）。 */
export const DEFAULT_CONTEXT_WINDOW = 128000
export const MIN_CONTEXT_WINDOW = 8000
export const MAX_CONTEXT_WINDOW = 2_000_000

/** 上下文长度的文本输入是否合法（空为默认）。 */
export function contextWindowValid(v: string): boolean {
  const t = v.trim()
  return t === '' || (/^\d+$/.test(t) && Number(t) >= MIN_CONTEXT_WINDOW && Number(t) <= MAX_CONTEXT_WINDOW)
}

/** 要加入 zeokeel.yaml 的配置片段（模块开关只在配置文件中，第 15.1.2 节）。 */
export const ENABLE_SNIPPET = 'assistant:\n  enabled: true'

/** 各提供方的地址与模型示例（占位提示）。 */
export const EXAMPLES: Record<AssistantProvider, { baseUrl: string; model: string }> = {
  openai_compatible: { baseUrl: 'https://dashscope.aliyuncs.com/compatible-mode/v1', model: 'qwen-max' },
  openai_responses: { baseUrl: 'https://api.openai.com/v1', model: 'gpt-5' },
  anthropic: { baseUrl: 'https://api.anthropic.com', model: 'claude-opus-5-5' },
}

const KEY = {
  provider: 'assistant.provider',
  baseUrl: 'assistant.base_url',
  apiKey: 'assistant.api_key',
  model: 'assistant.model',
  maxTokensPerDay: 'assistant.max_tokens_per_day',
  maxFixRounds: 'assistant.max_fix_rounds',
  maxOutputTokens: 'assistant.max_output_tokens',
  supportsVision: 'assistant.supports_vision',
  contextWindow: 'assistant.context_window',
  modelParams: 'assistant.model_params',
} as const

/** 由 "AI 模型" 页管理、通用系统设置页不再列出的键。 */
export function isAssistantKey(key: string): boolean {
  return key.startsWith('assistant.')
}

/** 已保存的设置（platform.settings.get；密钥只知道是否已设置）。 */
export interface SavedAi {
  provider?: string
  baseUrl?: string
  model?: string
  maxTokensPerDay?: number
  maxFixRounds?: number
  maxOutputTokens?: number
  contextWindow?: number
  /** 支持读图（ADR-430）；未设置时按协议与模型名推断。 */
  supportsVision?: boolean
  /** 默认模型的模型参数（assistant.model_params，ADR-520）；未设置或为空对象时缺省。 */
  modelParams?: Record<string, unknown>
  hasApiKey: boolean
}

export interface AiForm {
  provider: AssistantProvider
  baseUrl: string
  model: string
  /** 文本输入；空为不限。 */
  maxTokensPerDay: string
  maxFixRounds: string
  /** 文本输入；空为默认 16000。 */
  maxOutputTokens: string
  /** 上下文长度（ADR-465）；文本输入，空为默认 128000。 */
  contextWindow: string
  /** 为 true 时输入新密钥（未设置过密钥时始终为 true）。 */
  replaceKey: boolean
  apiKey: string
  /** 支持读图开关（ADR-430）。 */
  vision: boolean
  /** 管理员设置过（已保存或在本页改过）；为 false 时开关随协议与模型名推断。 */
  visionTouched: boolean
}

export type AiField =
  | 'baseUrl'
  | 'model'
  | 'apiKey'
  | 'maxTokensPerDay'
  | 'maxFixRounds'
  | 'maxOutputTokens'
  | 'contextWindow'
export type AiErrorReason = 'required' | 'url' | 'tooLong' | 'integer' | 'range' | 'outputRange' | 'contextRange'
export type AiErrors = Partial<Record<AiField, AiErrorReason>>

const str = (v: unknown): string | undefined => (typeof v === 'string' ? v : undefined)
const num = (v: unknown): number | undefined => (typeof v === 'number' && Number.isFinite(v) ? v : undefined)

export function savedFromSettings(settings: Record<string, unknown>): SavedAi {
  const s: SavedAi = { hasApiKey: settings[KEY.apiKey] !== undefined && settings[KEY.apiKey] !== null }
  const provider = str(settings[KEY.provider])
  const baseUrl = str(settings[KEY.baseUrl])
  const model = str(settings[KEY.model])
  const tokens = num(settings[KEY.maxTokensPerDay])
  const fix = num(settings[KEY.maxFixRounds])
  const out = num(settings[KEY.maxOutputTokens])
  if (provider !== undefined) s.provider = provider
  if (baseUrl !== undefined) s.baseUrl = baseUrl
  if (model !== undefined) s.model = model
  if (tokens !== undefined) s.maxTokensPerDay = tokens
  if (fix !== undefined) s.maxFixRounds = fix
  if (out !== undefined) s.maxOutputTokens = out
  const ctx = num(settings[KEY.contextWindow])
  if (ctx !== undefined) s.contextWindow = ctx
  const vision = settings[KEY.supportsVision]
  if (typeof vision === 'boolean') s.supportsVision = vision
  const params = settings[KEY.modelParams]
  if (params && typeof params === 'object' && !Array.isArray(params) && Object.keys(params).length > 0) {
    s.modelParams = params as Record<string, unknown>
  }
  return s
}

function isProvider(v: string | undefined): v is AssistantProvider {
  return v !== undefined && (PROVIDERS as readonly string[]).includes(v)
}

export function formFromSaved(s: SavedAi): AiForm {
  const provider = isProvider(s.provider) ? s.provider : 'openai_compatible'
  return {
    provider,
    baseUrl: s.baseUrl ?? '',
    model: s.model ?? '',
    maxTokensPerDay: s.maxTokensPerDay ? String(s.maxTokensPerDay) : '',
    maxFixRounds: String(s.maxFixRounds ?? DEFAULT_FIX_ROUNDS),
    maxOutputTokens: String(s.maxOutputTokens ?? DEFAULT_OUTPUT_TOKENS),
    contextWindow: String(s.contextWindow ?? DEFAULT_CONTEXT_WINDOW),
    replaceKey: !s.hasApiKey,
    apiKey: '',
    vision: s.supportsVision ?? inferModelVision(provider, s.model ?? ''),
    visionTouched: s.supportsVision !== undefined,
  }
}

/** 改协议或模型名：管理员没动过读图开关时，开关跟随推断值（ADR-430）。 */
export function withModelChange<F extends { provider: string; model: string; vision: boolean; visionTouched: boolean }>(
  f: F,
  patch: Partial<Pick<F, 'provider' | 'model'>>,
): F {
  const next = { ...f, ...patch }
  return next.visionTouched ? next : { ...next, vision: inferModelVision(next.provider, next.model) }
}

const INT = /^\d+$/

/** 校验表单（规则同后端 validateAssistantSetting）。hasApiKey：是否已保存过密钥。 */
export function aiErrors(f: AiForm, hasApiKey: boolean): AiErrors {
  const e: AiErrors = {}
  const url = f.baseUrl.trim()
  if (!url) e.baseUrl = 'required'
  else if (!httpUrl(url)) e.baseUrl = 'url'
  const model = f.model.trim()
  if (!model && f.provider !== 'anthropic') e.model = 'required'
  else if (model.length > 200) e.model = 'tooLong'
  if ((f.replaceKey || !hasApiKey) && f.apiKey === '') e.apiKey = 'required'
  const tokens = f.maxTokensPerDay.trim()
  if (tokens !== '' && !INT.test(tokens)) e.maxTokensPerDay = 'integer'
  const fix = f.maxFixRounds.trim()
  if (fix !== '' && (!INT.test(fix) || Number(fix) > MAX_FIX_ROUNDS)) e.maxFixRounds = 'range'
  const out = f.maxOutputTokens.trim()
  if (out !== '' && (!INT.test(out) || Number(out) < MIN_OUTPUT_TOKENS || Number(out) > MAX_OUTPUT_TOKENS)) {
    e.maxOutputTokens = 'outputRange'
  }
  if (!contextWindowValid(f.contextWindow)) e.contextWindow = 'contextRange'
  return e
}

/** 只含有变化的项的批量更新；没有变化时为 undefined。 */
export function batchPayload(f: AiForm, s: SavedAi): SettingsBatchUpdateInput | undefined {
  const values: Record<string, unknown> = {}
  const put = (key: string, next: unknown, prev: unknown) => {
    if (next !== prev) values[key] = next
  }
  put(KEY.provider, f.provider, s.provider)
  put(KEY.baseUrl, f.baseUrl.trim(), s.baseUrl)
  const model = f.model.trim()
  if (model !== '' || s.model !== undefined) put(KEY.model, model, s.model)
  const tokens = f.maxTokensPerDay.trim() === '' ? 0 : Number(f.maxTokensPerDay.trim())
  put(KEY.maxTokensPerDay, tokens, s.maxTokensPerDay ?? 0)
  const fix = f.maxFixRounds.trim() === '' ? DEFAULT_FIX_ROUNDS : Number(f.maxFixRounds.trim())
  put(KEY.maxFixRounds, fix, s.maxFixRounds ?? DEFAULT_FIX_ROUNDS)
  const output = f.maxOutputTokens.trim() === '' ? DEFAULT_OUTPUT_TOKENS : Number(f.maxOutputTokens.trim())
  put(KEY.maxOutputTokens, output, s.maxOutputTokens ?? DEFAULT_OUTPUT_TOKENS)
  const ctx = f.contextWindow.trim() === '' ? DEFAULT_CONTEXT_WINDOW : Number(f.contextWindow.trim())
  put(KEY.contextWindow, ctx, s.contextWindow ?? DEFAULT_CONTEXT_WINDOW)
  if (f.visionTouched) put(KEY.supportsVision, f.vision, s.supportsVision)
  const out: SettingsBatchUpdateInput = {}
  if (Object.keys(values).length > 0) out.values = values
  if ((f.replaceKey || !s.hasApiKey) && f.apiKey !== '') out.secrets = { [KEY.apiKey]: f.apiKey }
  return out.values || out.secrets ? out : undefined
}

/** 只保留给定设置项的批量更新（页面上默认渠道、默认模型、用量限制分别保存，ADR-491）。 */
export function pickPayload(
  p: SettingsBatchUpdateInput | undefined,
  keys: readonly string[],
): SettingsBatchUpdateInput | undefined {
  if (!p) return undefined
  const pick = (r: Record<string, unknown> | undefined) => {
    const o: Record<string, unknown> = {}
    for (const [k, v] of Object.entries(r ?? {})) if (keys.includes(k)) o[k] = v
    return Object.keys(o).length > 0 ? o : undefined
  }
  const values = pick(p.values)
  const secrets = pick(p.secrets) as Record<string, string> | undefined
  const out: SettingsBatchUpdateInput = {}
  if (values) out.values = values
  if (secrets) out.secrets = secrets
  return values || secrets ? out : undefined
}

const pickErrors = (e: AiErrors, fields: readonly AiField[]): AiErrors => {
  const o: AiErrors = {}
  for (const f of fields) if (e[f]) o[f] = e[f]
  return o
}

const LIMIT_FIELDS: readonly AiField[] = ['maxTokensPerDay', 'maxFixRounds']

/** 用量限制（每日 token 上限、自动修复轮数）的校验。 */
export function limitsErrors(f: AiForm): AiErrors {
  return pickErrors(aiErrors(f, true), LIMIT_FIELDS)
}

/** 用量限制只提交这两项。 */
export function limitsPayload(f: AiForm, s: SavedAi): SettingsBatchUpdateInput | undefined {
  return pickPayload(batchPayload(f, s), [KEY.maxTokensPerDay, KEY.maxFixRounds])
}

/** 默认渠道（协议、地址、密钥）的校验；withModel：默认模型还没有模型名时一并填写。 */
export function connectionErrors(f: AiForm, hasApiKey: boolean, withModel: boolean): AiErrors {
  return pickErrors(aiErrors(f, hasApiKey), withModel ? ['baseUrl', 'apiKey', 'model'] : ['baseUrl', 'apiKey'])
}

/** 默认渠道只提交协议、地址与密钥（withModel 时加上模型名）。 */
export function connectionPayload(f: AiForm, s: SavedAi, withModel: boolean): SettingsBatchUpdateInput | undefined {
  const keys: string[] = [KEY.provider, KEY.baseUrl, KEY.apiKey]
  if (withModel) keys.push(KEY.model)
  return pickPayload(batchPayload(f, s), keys)
}

/** 默认模型参数的设置键（ADR-520）。 */
export const MODEL_PARAMS_KEY = KEY.modelParams

/** 默认模型的模型级设置项（模型名、输出上限、上下文长度、读图）。 */
export const DEFAULT_MODEL_KEYS: readonly string[] = [
  KEY.model,
  KEY.maxOutputTokens,
  KEY.contextWindow,
  KEY.supportsVision,
]

/** 测试连接的参数：表单当前值；未替换密钥时不带 apiKey（后端沿用已保存的）。 */
export function probeInput(f: AiForm): AssistantTestInput {
  const p: AssistantTestInput = { provider: f.provider, baseUrl: f.baseUrl.trim() }
  const model = f.model.trim()
  if (model) p.model = model
  if (f.replaceKey && f.apiKey !== '') p.apiKey = f.apiKey
  return p
}

/** 今日用量：limit 缺省表示不限；percent 截断到 100。 */
export function usageOf(st: AssistantSystemStatus): { used: number; limit?: number; percent?: number } {
  const used = st.tokensToday ?? 0
  const limit = st.maxTokensPerDay ?? 0
  if (limit <= 0) return { used }
  return { used, limit, percent: Math.min(100, Math.round((used / limit) * 100)) }
}
