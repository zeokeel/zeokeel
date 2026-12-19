import { describe, expect, it } from 'vitest'
import { aiErrors, batchPayload, formFromSaved, savedFromSettings } from './aiModel.ts'
import { emptyModelForm, modelFormErrors, modelFormFrom, modelSaveInput } from './aiModelList.ts'

// 上下文长度按模型设置（ADR-465）：默认模型写 assistant.context_window，其他模型随 platform.ai_model.save 提交；8000–2000000，空为默认 128000。
describe('上下文长度', () => {
  const settings = {
    'assistant.provider': 'openai_compatible',
    'assistant.base_url': 'https://a/v1',
    'assistant.model': 'm',
    'assistant.api_key': '***',
  }
  it('默认模型：还原、校验、只在有变化时提交', () => {
    const saved = savedFromSettings(settings)
    const f = formFromSaved(saved)
    expect(f.contextWindow).toBe('128000')
    for (const v of ['7999', '2000001', '1.5', 'abc'])
      expect(aiErrors({ ...f, contextWindow: v }, true).contextWindow).toBe('contextRange')
    for (const v of ['8000', '2000000', ''])
      expect(aiErrors({ ...f, contextWindow: v }, true).contextWindow).toBeUndefined()
    expect(batchPayload({ ...f, contextWindow: '32000' }, saved)).toEqual({
      values: { 'assistant.context_window': 32000 },
    })
    expect(batchPayload({ ...f, contextWindow: '' }, saved)).toBeUndefined()
    const s2 = savedFromSettings({ ...settings, 'assistant.context_window': 64000 })
    expect(formFromSaved(s2).contextWindow).toBe('64000')
  })
  it('其他模型：空提交 null，已保存的值还原', () => {
    const f = { ...emptyModelForm(), baseUrl: 'https://b/v1', model: 'x', apiKey: 'sk' }
    expect(modelFormErrors({ ...f, contextWindow: '100' }).contextWindow).toBe('contextRange')
    expect(modelSaveInput(f).contextWindow).toBeNull()
    expect(modelSaveInput({ ...f, contextWindow: '8000' }).contextWindow).toBe(8000)
    const m = modelFormFrom({
      key: 'm1',
      title: '',
      provider: 'openai_compatible',
      baseUrl: 'https://b/v1',
      model: 'x',
      apiKeySet: true,
      isDefault: false,
      contextWindow: 32000,
    })
    expect(m.contextWindow).toBe('32000')
  })
})
