import { describe, expect, it } from 'vitest'
import {
  type AiForm,
  aiErrors,
  batchPayload,
  connectionErrors,
  connectionPayload,
  ENABLE_SNIPPET,
  formFromSaved,
  isAssistantKey,
  limitsErrors,
  limitsPayload,
  probeInput,
  savedFromSettings,
  usageOf,
  withModelChange,
} from './aiModel.ts'

const settings = {
  'assistant.provider': 'openai_compatible',
  'assistant.base_url': 'https://llm.example.com/v1',
  'assistant.api_key': '***',
  'assistant.model': 'qwen-max',
  'assistant.max_tokens_per_day': 200000,
  'site.name': 'x',
}

describe('savedFromSettings / formFromSaved', () => {
  it('取出 assistant.* 设置；密钥只记录是否已设置，从不进入表单', () => {
    const saved = savedFromSettings(settings)
    expect(saved).toEqual({
      provider: 'openai_compatible',
      baseUrl: 'https://llm.example.com/v1',
      model: 'qwen-max',
      maxTokensPerDay: 200000,
      hasApiKey: true,
    })
    const f = formFromSaved(saved)
    expect(f.apiKey).toBe('')
    expect(f.replaceKey).toBe(false)
    expect(f.maxFixRounds).toBe('3')
    expect(f.maxOutputTokens).toBe('16000')
    expect(f.maxTokensPerDay).toBe('200000')
    expect(JSON.stringify(f)).not.toContain('***')
  })
  it('OpenAI Responses 协议与默认模型的参数（ADR-520）', () => {
    const saved = savedFromSettings({
      'assistant.provider': 'openai_responses',
      'assistant.model_params': { temperature: 0.2 },
    })
    expect(saved.provider).toBe('openai_responses')
    expect(saved.modelParams).toEqual({ temperature: 0.2 })
    expect(formFromSaved(saved).provider).toBe('openai_responses')
    expect(savedFromSettings({ 'assistant.model_params': [1] }).modelParams).toBeUndefined()
  })
  it('未设置密钥时表单直接要求输入', () => {
    const f = formFromSaved(savedFromSettings({}))
    expect(f.replaceKey).toBe(true)
    expect(f.provider).toBe('openai_compatible')
  })
})

describe('aiErrors（与后端 validateAssistantSetting 一致）', () => {
  const base = (): AiForm => formFromSaved(savedFromSettings(settings))
  it('合法表单没有错误', () => {
    expect(aiErrors(base(), true)).toEqual({})
  })
  it('地址必须是 http(s) 且带主机', () => {
    for (const baseUrl of ['', 'llm.example.com', 'ftp://x', 'https://']) {
      expect(aiErrors({ ...base(), baseUrl }, true).baseUrl).toBeDefined()
    }
    expect(aiErrors({ ...base(), baseUrl: 'http://10.0.0.8:8000/v1' }, true).baseUrl).toBeUndefined()
  })
  it('模型名：openai_compatible 必填，anthropic 可省略（默认模型）；最多 200 个字符', () => {
    expect(aiErrors({ ...base(), model: '  ' }, true).model).toBe('required')
    expect(aiErrors({ ...base(), provider: 'anthropic', model: '' }, true).model).toBeUndefined()
    expect(aiErrors({ ...base(), provider: 'openai_responses', model: '' }, true).model).toBe('required')
    expect(aiErrors({ ...base(), model: 'x'.repeat(201) }, true).model).toBe('tooLong')
  })
  it('自动修复轮数 0–5 的整数；每日上限为不小于 0 的整数', () => {
    expect(aiErrors({ ...base(), maxFixRounds: '6' }, true).maxFixRounds).toBe('range')
    expect(aiErrors({ ...base(), maxFixRounds: '2.5' }, true).maxFixRounds).toBe('range')
    expect(aiErrors({ ...base(), maxFixRounds: '0' }, true).maxFixRounds).toBeUndefined()
    expect(aiErrors({ ...base(), maxTokensPerDay: '-1' }, true).maxTokensPerDay).toBe('integer')
    expect(aiErrors({ ...base(), maxTokensPerDay: '1.5' }, true).maxTokensPerDay).toBe('integer')
    expect(aiErrors({ ...base(), maxTokensPerDay: '' }, true).maxTokensPerDay).toBeUndefined()
  })
  it('单次输出上限 1024–131072 的整数（空为默认 16000）', () => {
    for (const v of ['1023', '131073', '1.5', '-1', 'abc']) {
      expect(aiErrors({ ...base(), maxOutputTokens: v }, true).maxOutputTokens).toBe('outputRange')
    }
    for (const v of ['1024', '16000', '131072', '']) {
      expect(aiErrors({ ...base(), maxOutputTokens: v }, true).maxOutputTokens).toBeUndefined()
    }
  })
  it('密钥：未设置或正在替换时必填', () => {
    expect(aiErrors({ ...base(), replaceKey: true, apiKey: '' }, true).apiKey).toBe('required')
    expect(aiErrors({ ...base(), replaceKey: false }, false).apiKey).toBe('required')
    expect(aiErrors({ ...base(), replaceKey: true, apiKey: 'sk-new' }, true).apiKey).toBeUndefined()
  })
})

describe('batchPayload', () => {
  const saved = savedFromSettings(settings)
  it('只提交有变化的项；密钥未替换时不提交', () => {
    const f = formFromSaved(saved)
    expect(batchPayload(f, saved)).toBeUndefined()
    expect(batchPayload({ ...f, model: 'qwen-plus', maxFixRounds: '2' }, saved)).toEqual({
      values: { 'assistant.model': 'qwen-plus', 'assistant.max_fix_rounds': 2 },
    })
  })
  it('单次输出上限：有变化时提交；已保存的值还原到表单', () => {
    const f = formFromSaved(saved)
    expect(batchPayload({ ...f, maxOutputTokens: '32000' }, saved)).toEqual({
      values: { 'assistant.max_output_tokens': 32000 },
    })
    expect(batchPayload({ ...f, maxOutputTokens: '' }, saved)).toBeUndefined()
    const s2 = savedFromSettings({ ...settings, 'assistant.max_output_tokens': 8192 })
    expect(s2.maxOutputTokens).toBe(8192)
    expect(formFromSaved(s2).maxOutputTokens).toBe('8192')
    expect(batchPayload({ ...formFromSaved(s2), maxOutputTokens: '' }, s2)).toEqual({
      values: { 'assistant.max_output_tokens': 16000 },
    })
  })
  it('替换密钥时密钥放在 secrets 中；地址去掉首尾空白', () => {
    const f = { ...formFromSaved(saved), replaceKey: true, apiKey: 'sk-new', baseUrl: ' https://b/v1 ' }
    expect(batchPayload(f, saved)).toEqual({
      values: { 'assistant.base_url': 'https://b/v1' },
      secrets: { 'assistant.api_key': 'sk-new' },
    })
  })
  it('清空每日上限即为不限（0）；默认值未保存过时不提交', () => {
    const f = formFromSaved(saved)
    expect(batchPayload({ ...f, maxTokensPerDay: '' }, saved)).toEqual({
      values: { 'assistant.max_tokens_per_day': 0 },
    })
    const empty = savedFromSettings({})
    const g = { ...formFromSaved(empty), baseUrl: 'https://x/v1', model: 'm', apiKey: 'k' }
    expect(batchPayload(g, empty)).toEqual({
      values: {
        'assistant.provider': 'openai_compatible',
        'assistant.base_url': 'https://x/v1',
        'assistant.model': 'm',
      },
      secrets: { 'assistant.api_key': 'k' },
    })
  })
})

describe('probeInput', () => {
  it('以表单当前值测试；未替换密钥时不带 apiKey（后端沿用已保存的）', () => {
    const f = formFromSaved(savedFromSettings(settings))
    expect(probeInput(f)).toEqual({
      provider: 'openai_compatible',
      baseUrl: 'https://llm.example.com/v1',
      model: 'qwen-max',
    })
    expect(probeInput({ ...f, replaceKey: true, apiKey: 'sk-1' }).apiKey).toBe('sk-1')
  })
})

describe('其他', () => {
  it('usageOf：上限为 0 时不限', () => {
    expect(usageOf({ enabled: true, configured: true, tokensToday: 50, maxTokensPerDay: 200 })).toEqual({
      used: 50,
      limit: 200,
      percent: 25,
    })
    expect(usageOf({ enabled: true, configured: true, tokensToday: 50, maxTokensPerDay: 0 })).toEqual({ used: 50 })
    expect(usageOf({ enabled: true, configured: true, tokensToday: 900, maxTokensPerDay: 100 }).percent).toBe(100)
  })
  it('isAssistantKey 与配置片段', () => {
    expect(isAssistantKey('assistant.api_key')).toBe(true)
    expect(isAssistantKey('site.name')).toBe(false)
    expect(ENABLE_SNIPPET).toBe('assistant:\n  enabled: true')
  })
})

describe('支持读图（ADR-430）', () => {
  it('未设置时按协议与模型名推断；已设置时取保存值', () => {
    expect(formFromSaved(savedFromSettings(settings)).vision).toBe(false) // qwen-max
    const anth = formFromSaved(savedFromSettings({ 'assistant.provider': 'anthropic' }))
    expect(anth.vision).toBe(true)
    expect(anth.visionTouched).toBe(false)
    const set = savedFromSettings({ ...settings, 'assistant.supports_vision': true })
    expect(set.supportsVision).toBe(true)
    expect(formFromSaved(set)).toMatchObject({ vision: true, visionTouched: true })
  })
  it('改协议或模型名时，管理员没动过开关就跟随推断；动过之后不再跟随', () => {
    const f = formFromSaved(savedFromSettings(settings))
    const g = withModelChange(f, { model: 'qwen-vl-max' })
    expect(g).toMatchObject({ model: 'qwen-vl-max', vision: true })
    const h = withModelChange({ ...f, vision: false, visionTouched: true }, { model: 'qwen-vl-max' })
    expect(h.vision).toBe(false)
  })
  it('只在管理员改过开关且与保存值不同时提交 assistant.supports_vision', () => {
    const saved = savedFromSettings(settings)
    const f = formFromSaved(saved)
    expect(batchPayload(f, saved)).toBeUndefined()
    expect(batchPayload({ ...f, vision: true, visionTouched: true }, saved)).toEqual({
      values: { 'assistant.supports_vision': true },
    })
    const set = savedFromSettings({ ...settings, 'assistant.supports_vision': true })
    expect(batchPayload({ ...formFromSaved(set), vision: true, visionTouched: true }, set)).toBeUndefined()
  })
})

// 页面拆成默认渠道（接入方式）、默认模型、用量限制三处分别保存（ADR-491）：每处只提交自己的设置项。
describe('分开保存', () => {
  const fresh = savedFromSettings({})
  it('用量限制只提交每日上限与修复轮数；全新安装也不会带上协议、地址等', () => {
    const f = formFromSaved(fresh)
    expect(limitsPayload(f, fresh)).toBeUndefined()
    expect(limitsPayload({ ...f, maxTokensPerDay: '5000', maxFixRounds: '2' }, fresh)).toEqual({
      values: { 'assistant.max_tokens_per_day': 5000, 'assistant.max_fix_rounds': 2 },
    })
    expect(limitsErrors({ ...f, maxFixRounds: '9' })).toEqual({ maxFixRounds: 'range' })
    expect(limitsErrors({ ...f, baseUrl: 'bad' })).toEqual({})
  })
  it('默认渠道只提交协议、地址与密钥；没有模型名时一并提交模型名', () => {
    const f = { ...formFromSaved(fresh), baseUrl: 'https://a/v1', apiKey: 'sk-1', maxOutputTokens: '9999' }
    expect(connectionPayload(f, fresh, false)).toEqual({
      values: { 'assistant.provider': 'openai_compatible', 'assistant.base_url': 'https://a/v1' },
      secrets: { 'assistant.api_key': 'sk-1' },
    })
    expect(connectionPayload({ ...f, model: 'qwen-max' }, fresh, true)?.values).toMatchObject({
      'assistant.model': 'qwen-max',
    })
    expect(connectionErrors(formFromSaved(fresh), false, false)).toEqual({ baseUrl: 'required', apiKey: 'required' })
    expect(connectionErrors(formFromSaved(fresh), false, true)).toMatchObject({ model: 'required' })
  })
})
