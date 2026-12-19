// "AI 模型" 页 "更多模型" 卡片（第 21.15 节，ADR-279、ADR-280）的表单逻辑：模型表单（新增 / 编辑，密钥永不回显）、
// 测试连接参数、按用途选用的草稿与提交。员工侧没有模型选择。
import type {
  AiModelListOutput,
  AiModelPurpose,
  AiModelSaveInput,
  AiModelView,
  AssistantProvider,
  AssistantTestInput,
} from '@zeokeel/api-client'
import { AI_MODEL_PURPOSES, httpUrl, inferModelVision } from '@zeokeel/api-client'
import { contextWindowValid, MAX_OUTPUT_TOKENS, MIN_OUTPUT_TOKENS } from './aiModel.ts'

export const MAX_MODEL_TITLE = 40

export interface ModelForm {
  title: string
  provider: AssistantProvider
  baseUrl: string
  model: string
  /** 文本输入；空为默认 16000。 */
  maxOutputTokens: string
  /** 上下文长度（ADR-465）；文本输入，空为默认 128000。 */
  contextWindow: string
  /** 编辑已有模型时是否替换密钥；新增时始终需要密钥。 */
  replaceKey: boolean
  apiKey: string
  /** 编辑已有模型（有已保存的密钥）。 */
  existing: boolean
  /** 支持读图（ADR-430）。 */
  vision: boolean
  /** 管理员设置过；为 false 时随协议与模型名推断（编辑时保存为自动判断）。 */
  visionTouched: boolean
}

export type ModelField = 'title' | 'baseUrl' | 'model' | 'apiKey' | 'maxOutputTokens' | 'contextWindow'
export type ModelErrorReason = 'required' | 'url' | 'tooLong' | 'outputRange' | 'contextRange'
export type ModelErrors = Partial<Record<ModelField, ModelErrorReason>>

/** 名称为空时显示模型名。 */
export function modelLabel(m: Pick<AiModelView, 'title' | 'model'>): string {
  return m.title.trim() || m.model
}

/** 有两个以上模型时才显示 "按用途选用"（只配一个模型时界面保持简洁）。 */
export function showRouting(l: AiModelListOutput): boolean {
  return l.models.length > 1
}

export function emptyModelForm(): ModelForm {
  return {
    title: '',
    provider: 'openai_compatible',
    baseUrl: '',
    model: '',
    maxOutputTokens: '',
    contextWindow: '',
    replaceKey: true,
    apiKey: '',
    existing: false,
    vision: false,
    visionTouched: false,
  }
}

export function modelFormFrom(m: AiModelView): ModelForm {
  return {
    title: m.title,
    provider: m.provider === 'anthropic' ? 'anthropic' : 'openai_compatible',
    baseUrl: m.baseUrl,
    model: m.model,
    maxOutputTokens: m.maxOutputTokens ? String(m.maxOutputTokens) : '',
    contextWindow: m.contextWindow ? String(m.contextWindow) : '',
    replaceKey: !m.apiKeySet,
    apiKey: '',
    existing: m.apiKeySet,
    vision: m.vision ?? inferModelVision(m.provider, m.model),
    visionTouched: m.visionAuto === false,
  }
}

const INT = /^\d+$/

/** 校验（与后端 platform.ai_model.save 一致）。 */
export function modelFormErrors(f: ModelForm): ModelErrors {
  const e: ModelErrors = {}
  if (f.title.trim().length > MAX_MODEL_TITLE) e.title = 'tooLong'
  const url = f.baseUrl.trim()
  if (!url) e.baseUrl = 'required'
  else if (!httpUrl(url)) e.baseUrl = 'url'
  const model = f.model.trim()
  if (!model) e.model = 'required'
  else if (model.length > 200) e.model = 'tooLong'
  if ((f.replaceKey || !f.existing) && f.apiKey.trim() === '') e.apiKey = 'required'
  const out = f.maxOutputTokens.trim()
  if (out !== '' && (!INT.test(out) || Number(out) < MIN_OUTPUT_TOKENS || Number(out) > MAX_OUTPUT_TOKENS)) {
    e.maxOutputTokens = 'outputRange'
  }
  if (!contextWindowValid(f.contextWindow)) e.contextWindow = 'contextRange'
  return e
}

export function modelSaveInput(f: ModelForm, key?: string): AiModelSaveInput {
  const out = f.maxOutputTokens.trim()
  const input: AiModelSaveInput = {
    ...(key ? { key } : {}),
    title: f.title.trim(),
    provider: f.provider,
    baseUrl: f.baseUrl.trim(),
    model: f.model.trim(),
    maxOutputTokens: out === '' ? null : Number(out),
    contextWindow: f.contextWindow.trim() === '' ? null : Number(f.contextWindow.trim()),
  }
  if ((f.replaceKey || !f.existing) && f.apiKey.trim() !== '') input.apiKey = f.apiKey.trim()
  // 新建时总是带上开关值；编辑时只有管理员设置过才提交，否则保持自动判断
  if (!key || f.visionTouched) input.vision = f.vision
  return input
}

/** 测试连接：已保存的模型带 modelKey（省略的密钥取该模型已保存的）。 */
export function modelTestInput(f: ModelForm, key?: string): AssistantTestInput {
  const p: AssistantTestInput = { ...(key ? { modelKey: key } : {}), provider: f.provider, baseUrl: f.baseUrl.trim() }
  const model = f.model.trim()
  if (model) p.model = model
  if ((f.replaceKey || !f.existing) && f.apiKey.trim() !== '') p.apiKey = f.apiKey.trim()
  return p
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
