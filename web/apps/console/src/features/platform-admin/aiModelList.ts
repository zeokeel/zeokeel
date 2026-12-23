// "模型与用途" 页 "渠道与模型"（第 21.15 节，ADR-279、ADR-280、ADR-491）的表单逻辑：按渠道分组、渠道表单（密钥永不回显）、
// 渠道下的模型表单（只有名称、模型名与参数）、默认模型的设置项、测试连接参数、模型价目、按用途选用的草稿与提交。员工侧没有模型选择。
import type {
  AiChannelSaveInput,
  AiChannelView,
  AiModelListOutput,
  AiModelPurpose,
  AiModelSaveInput,
  AiModelView,
  AssistantProvider,
  AssistantTestInput,
  SettingsBatchUpdateInput,
} from '@zeokeel/api-client'
import { AI_MODEL_PURPOSES, DEFAULT_AI_CHANNEL, httpUrl, inferModelVision } from '@zeokeel/api-client'
import {
  batchPayload,
  contextWindowValid,
  DEFAULT_MODEL_KEYS,
  formFromSaved,
  MAX_OUTPUT_TOKENS,
  MIN_OUTPUT_TOKENS,
  MODEL_PARAMS_KEY,
  pickPayload,
  type SavedAi,
} from './aiModel.ts'
import type { BillingPrice } from './billingLogic.ts'
import { canonicalJson, type ParamRow, paramsInvalid, paramsToRows, rowsToParams } from './modelParams.ts'

export const MAX_MODEL_TITLE = 40

/** 渠道下的模型表单：接入方式与密钥取渠道（ADR-491）。 */
export interface ModelForm {
  title: string
  /** 所属渠道的协议（只用于推断读图，不提交）。 */
  provider: AssistantProvider
  model: string
  /** 文本输入；空为默认 16000。 */
  maxOutputTokens: string
  /** 上下文长度（ADR-465）；文本输入，空为默认 128000。 */
  contextWindow: string
  /** 支持读图（ADR-430）。 */
  vision: boolean
  /** 管理员设置过；为 false 时随协议与模型名推断（编辑时保存为自动判断）。 */
  visionTouched: boolean
  /** 模型参数（ADR-520）的表格行。 */
  params: ParamRow[]
}

export type ModelField = 'title' | 'model' | 'maxOutputTokens' | 'contextWindow' | 'params'
export type ModelErrorReason = 'required' | 'url' | 'tooLong' | 'outputRange' | 'contextRange' | 'params'
export type ModelErrors = Partial<Record<ModelField, ModelErrorReason>>

/** 名称为空时显示模型名。 */
export function modelLabel(m: Pick<AiModelView, 'title' | 'model'>): string {
  return m.title.trim() || m.model
}

/** 有两个以上模型时才显示 "按用途选用"（只配一个模型时界面保持简洁）。 */
export function showRouting(l: AiModelListOutput): boolean {
  return l.models.length > 1
}

/** 渠道的协议字符串 → 表单协议（未配置或未知时按 OpenAI 兼容）。 */
export const asProvider = (p: string): AssistantProvider =>
  p === 'anthropic' || p === 'openai_responses' ? p : 'openai_compatible'

export function emptyModelForm(provider: AssistantProvider = 'openai_compatible'): ModelForm {
  return {
    title: '',
    provider,
    model: '',
    maxOutputTokens: '',
    contextWindow: '',
    vision: provider === 'anthropic',
    visionTouched: false,
    params: [],
  }
}

export function modelFormFrom(m: AiModelView): ModelForm {
  return {
    title: m.title,
    provider: asProvider(m.provider),
    model: m.model,
    maxOutputTokens: m.maxOutputTokens ? String(m.maxOutputTokens) : '',
    contextWindow: m.contextWindow ? String(m.contextWindow) : '',
    vision: m.vision ?? inferModelVision(m.provider, m.model),
    visionTouched: m.visionAuto === false,
    params: paramsToRows(m.params),
  }
}

const INT = /^\d+$/

/** 校验（与后端 platform.ai_model.save 一致）。 */
export function modelFormErrors(f: ModelForm): ModelErrors {
  const e: ModelErrors = {}
  if (f.title.trim().length > MAX_MODEL_TITLE) e.title = 'tooLong'
  const model = f.model.trim()
  if (!model) e.model = 'required'
  else if (model.length > 200) e.model = 'tooLong'
  const out = f.maxOutputTokens.trim()
  if (out !== '' && (!INT.test(out) || Number(out) < MIN_OUTPUT_TOKENS || Number(out) > MAX_OUTPUT_TOKENS)) {
    e.maxOutputTokens = 'outputRange'
  }
  if (!contextWindowValid(f.contextWindow)) e.contextWindow = 'contextRange'
  if (paramsInvalid(f.params, f.provider)) e.params = 'params'
  return e
}

/** 保存渠道下的模型：总是带 channelKey，不带接入参数（ADR-491）。 */
export function modelSaveInput(f: ModelForm, channelKey: string, key?: string): AiModelSaveInput {
  const out = f.maxOutputTokens.trim()
  const input: AiModelSaveInput = {
    ...(key ? { key } : {}),
    channelKey,
    title: f.title.trim(),
    model: f.model.trim(),
    maxOutputTokens: out === '' ? null : Number(out),
    contextWindow: f.contextWindow.trim() === '' ? null : Number(f.contextWindow.trim()),
    params: rowsToParams(f.params),
  }
  // 新建时总是带上开关值；编辑时只有管理员设置过才提交，否则保持自动判断
  if (!key || f.visionTouched) input.vision = f.vision
  return input
}

/** 测试连接：以 base 这个已保存的模型为底（接入方式与密钥取它的渠道），只换模型名；base 省略 = 默认模型。 */
export function modelTestInput(f: ModelForm, base?: string): AssistantTestInput {
  const p: AssistantTestInput = base ? { modelKey: base } : {}
  const model = f.model.trim()
  if (model) p.model = model
  p.params = rowsToParams(f.params) // 测试界面上的参数（未保存的也算，ADR-520）
  return p
}

/** 一个渠道与它下面的模型。 */
export interface ChannelGroup {
  channel: AiChannelView
  models: AiModelView[]
}

/** 按渠道分组：默认渠道在前（后端顺序）；旧后端没有 channels 时只有一个默认渠道，全部模型都在其中。 */
export function channelGroups(l: AiModelListOutput): ChannelGroup[] {
  const channels = l.channels ?? []
  if (channels.length === 0) {
    const def = l.models.find((m) => m.isDefault)
    return [
      {
        channel: {
          key: DEFAULT_AI_CHANNEL,
          title: '',
          provider: def?.provider ?? '',
          baseUrl: def?.baseUrl ?? '',
          apiKeySet: def?.apiKeySet ?? false,
          isDefault: true,
          models: l.models.length,
        },
        models: l.models,
      },
    ]
  }
  const of = (m: AiModelView) => m.channelKey || (m.isDefault ? DEFAULT_AI_CHANNEL : '')
  return channels.map((channel) => ({ channel, models: l.models.filter((m) => of(m) === channel.key) }))
}

/** 渠道名称：有名称用名称，没有时用服务地址的主机名；默认渠道返回 undefined（界面显示 "默认渠道"）。 */
export function channelName(ch: AiChannelView): string | undefined {
  if (ch.isDefault) return undefined
  if (ch.title.trim()) return ch.title.trim()
  try {
    return new URL(ch.baseUrl).host || ch.baseUrl
  } catch {
    return ch.baseUrl
  }
}

/** 测试连接以哪个模型为底：编辑用自己（默认模型不带 key）；新增在默认渠道用默认模型；其他渠道用渠道下第一个模型，没有时不能测试。 */
export function testBase(g: ChannelGroup, editing?: AiModelView): { ok: true; key?: string } | { ok: false } {
  if (editing) return editing.isDefault ? { ok: true } : { ok: true, key: editing.key }
  if (g.channel.isDefault) return { ok: true }
  const first = g.models[0]
  return first ? { ok: true, key: first.key } : { ok: false }
}

/** 渠道表单（密钥永不回显：只有 "是否替换" 与新输入的值）。 */
export interface ChannelForm {
  title: string
  provider: AssistantProvider
  baseUrl: string
  apiKey: string
  replaceKey: boolean
  /** 编辑已有渠道（有已保存的密钥）。 */
  existing: boolean
}
export type ChannelField = 'title' | 'baseUrl' | 'apiKey'
export type ChannelErrors = Partial<Record<ChannelField, ModelErrorReason>>

export function emptyChannelForm(): ChannelForm {
  return { title: '', provider: 'openai_compatible', baseUrl: '', apiKey: '', replaceKey: true, existing: false }
}

export function channelFormFrom(ch: AiChannelView): ChannelForm {
  return {
    title: ch.title,
    provider: asProvider(ch.provider),
    baseUrl: ch.baseUrl,
    apiKey: '',
    replaceKey: !ch.apiKeySet,
    existing: ch.apiKeySet,
  }
}

/** 校验（与后端 platform.ai_channel.save 一致）。 */
export function channelFormErrors(f: ChannelForm): ChannelErrors {
  const e: ChannelErrors = {}
  if (f.title.trim().length > MAX_MODEL_TITLE) e.title = 'tooLong'
  const url = f.baseUrl.trim()
  if (!url) e.baseUrl = 'required'
  else if (!httpUrl(url)) e.baseUrl = 'url'
  if ((f.replaceKey || !f.existing) && f.apiKey.trim() === '') e.apiKey = 'required'
  return e
}

export function channelSaveInput(f: ChannelForm, key?: string): AiChannelSaveInput {
  const input: AiChannelSaveInput = {
    ...(key ? { key } : {}),
    title: f.title.trim(),
    provider: f.provider,
    baseUrl: f.baseUrl.trim(),
  }
  if ((f.replaceKey || !f.existing) && f.apiKey.trim() !== '') input.apiKey = f.apiKey.trim()
  return input
}

/** 默认模型的表单（来自 assistant.* 设置；输出上限、上下文长度未设置时为空 = 默认值）。 */
export function defaultModelForm(s: SavedAi): ModelForm {
  const f = formFromSaved(s)
  return {
    title: '',
    provider: f.provider,
    model: f.model,
    maxOutputTokens: s.maxOutputTokens ? String(s.maxOutputTokens) : '',
    contextWindow: s.contextWindow ? String(s.contextWindow) : '',
    vision: f.vision,
    visionTouched: f.visionTouched,
    params: paramsToRows(s.modelParams),
  }
}

/** 默认模型只提交模型级设置项（模型名、输出上限、上下文长度、读图）；没有改动时为 undefined。 */
export function defaultModelPayload(f: ModelForm, s: SavedAi): SettingsBatchUpdateInput | undefined {
  const base = formFromSaved(s)
  const next = {
    ...base,
    model: f.model,
    maxOutputTokens: f.maxOutputTokens,
    contextWindow: f.contextWindow,
    vision: f.vision,
    visionTouched: f.visionTouched,
  }
  const out = pickPayload(batchPayload(next, s), DEFAULT_MODEL_KEYS) ?? {}
  // 模型参数（ADR-520）：有变化时提交；清空写 {}（设置值必须是对象）
  const params = rowsToParams(f.params)
  if (canonicalJson(params ?? {}) !== canonicalJson(s.modelParams ?? {})) {
    out.values = { ...out.values, [MODEL_PARAMS_KEY]: params ?? {} }
  }
  return out.values || out.secrets ? out : undefined
}

/** 模型名当前生效（没有结束时间）的最新价目。 */
export function activePrice(prices: readonly BillingPrice[] | undefined, model: string): BillingPrice | undefined {
  let best: BillingPrice | undefined
  for (const p of prices ?? []) {
    if (p.modelId !== model || p.effectiveTo) continue
    if (!best || p.effectiveFrom > best.effectiveFrom) best = p
  }
  return best
}

export interface RoutesDraft {
  /** 用途 → 模型 key；空串 = 默认模型。 */
  routes: Record<AiModelPurpose, string>
  lightAuto: boolean
}

export function routesDraft(l: AiModelListOutput): RoutesDraft {
  const routes = {} as Record<AiModelPurpose, string>
  for (const p of AI_MODEL_PURPOSES) routes[p] = l.routes[p] ?? ''
  return { routes, lightAuto: l.lightAuto }
}

export function routesPayload(d: RoutesDraft): { routes: Partial<Record<AiModelPurpose, string>>; lightAuto: boolean } {
  const routes: Partial<Record<AiModelPurpose, string>> = {}
  for (const p of AI_MODEL_PURPOSES) if (d.routes[p]) routes[p] = d.routes[p]
  return { routes, lightAuto: d.lightAuto }
}
