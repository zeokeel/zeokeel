// 多模型（第 21.15 节，ADR-279、ADR-280）：管理端 "AI 模型" 页的 "更多模型" 卡片。仅平台管理员、仅界面。
// 员工侧没有任何模型选择；平台按用途自动选用，未指定的用途用默认模型。
import type { AssistantProvider } from './assistantAdmin.ts'
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>
type MutOpts = { idempotencyKey?: string }

/** 可按用途指定模型的用途（顺序即界面顺序）。 */
export const AI_MODEL_PURPOSES = ['personal', 'data', 'build', 'routine', 'light'] as const
export type AiModelPurpose = (typeof AI_MODEL_PURPOSES)[number]

/** 一个模型（默认模型来自 assistant.* 设置；密钥只给是否已设置）。 */
export interface AiModelView {
  key: string
  /** 名称；空时界面显示模型名。 */
  title: string
  provider: AssistantProvider | ''
  baseUrl: string
  model: string
  maxOutputTokens?: number | null
  /** 上下文长度（token，ADR-465）；null = 未设置（按 128000）。 */
  contextWindow?: number | null
  apiKeySet: boolean
  isDefault: boolean
  configured?: boolean
  /** 当前有生效价目（计费 price_missing 联动）。 */
  priced?: boolean
  /** 实际使用该模型的用途。 */
  usedFor?: AiModelPurpose[]
  /** 支持读图（生效值，ADR-430）；旧后端缺失。 */
  vision?: boolean
  /** 读图开关是否为按协议与型号推断的值（管理员未设置）。 */
  visionAuto?: boolean
  /** 所属渠道（ADR-491）：default = 默认渠道；旧后端缺失。 */
  channelKey?: string
  /** 模型参数（ADR-520）：并入请求体顶层的自定义参数；null = 无，旧后端缺失。 */
  params?: Record<string, unknown> | null
}

/** 默认渠道的 key（即 assistant.* 设置，默认模型所在，ADR-491）。 */
export const DEFAULT_AI_CHANNEL = 'default'

/** 渠道：一套接入方式（协议、服务地址、API Key），模型挂在渠道下（ADR-491）。密钥只给是否已设置。 */
export interface AiChannelView {
  key: string
  /** 名称；空时界面显示服务地址的主机名。 */
  title: string
  provider: AssistantProvider | ''
  baseUrl: string
  apiKeySet: boolean
  isDefault: boolean
  /** 渠道下的模型数（默认渠道含默认模型）。 */
  models: number
}

export interface AiChannelSaveInput {
  /** 省略 = 新增（新增时 apiKey 必填）。不能是 default（默认渠道经 platform.settings.update 修改）。 */
  key?: string
  title: string
  provider: AssistantProvider
  baseUrl: string
  /** 修改时省略保留原密钥。 */
  apiKey?: string
}

export interface AiModelListOutput {
  models: AiModelView[]
  /** 渠道（第一个为默认渠道，ADR-491）；旧后端缺失。 */
  channels?: AiChannelView[]
  /** 用途 → 模型 key（只含有效的指定）。 */
  routes: Partial<Record<AiModelPurpose, string>>
  lightAuto: boolean
  purposes: AiModelPurpose[]
}

export interface AiModelSaveInput {
  /** 省略 = 新增。 */
  key?: string
  /** 所属渠道（ADR-491）；给出时接入方式与密钥取渠道，不需要 provider / baseUrl / apiKey。 */
  channelKey?: string
  title?: string
  /** 旧调用（不给 channelKey）时按这组接入参数自动建渠道。 */
  provider?: AssistantProvider
  baseUrl?: string
  model: string
  maxOutputTokens?: number | null
  /** 上下文长度（token，ADR-465）；null = 未设置（按 128000）。 */
  contextWindow?: number | null
  /** 新增必填；修改时省略保留原密钥。 */
  apiKey?: string
  /** 支持读图（ADR-430）：null = 恢复推断；省略 = 修改时不变、新增时推断。 */
  vision?: boolean | null
  /** 模型参数（ADR-520）：null 或 {} = 清除；省略 = 修改时不变、新增时无。 */
  params?: Record<string, unknown> | null
}

/** 默认模型的模型参数设置键（经 platform.settings.update 写入，JSON 对象，ADR-520）。 */
export const ASSISTANT_MODEL_PARAMS = 'assistant.model_params'

/** 模型参数的数量与大小上限、参数名规则（与后端 contract.ValidateModelParams 一致）。 */
export const MAX_MODEL_PARAMS = 20
export const MAX_MODEL_PARAMS_BYTES = 8 * 1024
export const MODEL_PARAM_KEY = /^[A-Za-z_][A-Za-z0-9_.-]{0,63}$/

/** 各协议由平台填写、不能用模型参数覆盖的请求体字段（与后端 contract.ReservedModelParams 一致）。 */
const RESERVED_MODEL_PARAMS: Record<AssistantProvider, readonly string[]> = {
  openai_compatible: ['model', 'messages', 'stream', 'stream_options', 'tools', 'max_tokens', 'max_completion_tokens'],
  openai_responses: ['model', 'input', 'instructions', 'stream', 'tools', 'max_output_tokens'],
  anthropic: ['model', 'messages', 'system', 'stream', 'tools', 'max_tokens'],
}

/** 协议的保留字段（按字母序）；协议为空（未知）时为全部协议的并集。 */
export function reservedModelParams(provider: AssistantProvider | ''): string[] {
  const all = provider === '' ? Object.values(RESERVED_MODEL_PARAMS).flat() : RESERVED_MODEL_PARAMS[provider]
  return [...new Set(all)].sort()
}

/** 默认模型 "支持读图" 的设置键（经 platform.settings.update 写入，ADR-430）。 */
export const ASSISTANT_SUPPORTS_VISION = 'assistant.supports_vision'

const VISION_HINTS = [
  'gpt-4o',
  'gpt-4.1',
  'gpt-4-turbo',
  'gpt-5',
  'vision',
  '-vl',
  'qvq',
  'omni',
  'gemini',
  'claude',
  'glm-4v',
  'glm-4.1v',
  'glm-4.5v',
  'llava',
  'pixtral',
  'internvl',
  'minicpm-v',
  'kimi-vl',
  'step-1v',
  'doubao-seed',
  'llama-4',
  'mistral-medium',
  'mistral-small-3',
]
const O_SERIES = /(^|\/)o[134](-|$)/

/**
 * 按协议与型号推断模型能否读图（ADR-430，第 21.15 节；与后端 platform.InferAIModelVision 同一规则）：
 * anthropic 一律支持；openai_compatible / openai_responses 按模型名中的已知视觉模型片段判断；其他不支持。
 */
export function inferModelVision(provider: string, model: string): boolean {
  if (provider === 'anthropic') return true
  if (provider !== 'openai_compatible' && provider !== 'openai_responses') return false
  const m = model.trim().toLowerCase()
  if (m === '') return false
  return VISION_HINTS.some((h) => m.includes(h)) || O_SERIES.test(m)
}

export function listAiModels(client: Caller, opts: { signal?: AbortSignal } = {}): Promise<AiModelListOutput> {
  return client.call<AiModelListOutput>('platform.ai_model.list', {}, opts.signal ? { signal: opts.signal } : {})
}

export function saveAiModel(client: Caller, input: AiModelSaveInput, opts: MutOpts = {}): Promise<AiModelView> {
  return client.call<AiModelView>('platform.ai_model.save', { ...input }, opts)
}

export function deleteAiModel(client: Caller, key: string, opts: MutOpts = {}): Promise<{ key: string }> {
  return client.call<{ key: string }>('platform.ai_model.delete', { key }, opts)
}

export function setDefaultAiModel(client: Caller, key: string, opts: MutOpts = {}): Promise<{ key: string }> {
  return client.call<{ key: string }>('platform.ai_model.set_default', { key }, opts)
}

export function setAiModelRoutes(
  client: Caller,
  input: { routes: Partial<Record<AiModelPurpose, string>>; lightAuto?: boolean },
  opts: MutOpts = {},
): Promise<AiModelListOutput> {
  return client.call<AiModelListOutput>('platform.ai_model.routes.set', { ...input }, opts)
}

export function saveAiChannel(client: Caller, input: AiChannelSaveInput, opts: MutOpts = {}): Promise<AiChannelView> {
  return client.call<AiChannelView>('platform.ai_channel.save', { ...input }, opts)
}

/** 删除渠道：渠道下还有模型时后端拒绝；默认渠道不能删除。 */
export function deleteAiChannel(client: Caller, key: string, opts: MutOpts = {}): Promise<{ key: string }> {
  return client.call<{ key: string }>('platform.ai_channel.delete', { key }, opts)
}
