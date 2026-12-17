import { describe, expect, it, vi } from 'vitest'
import { inferModelVision, saveAiModel } from './aiModels.ts'

// 模型 "支持读图" 的推断（ADR-430）：与后端 TestInferAIModelVision 同一组用例。
describe('inferModelVision', () => {
  const yes = [
    'gpt-4o',
    'GPT-4o-mini',
    'gpt-4.1-mini',
    'gpt-5',
    'o3',
    'o4-mini',
    'openai/o1',
    'qwen-vl-max',
    'qwen2.5-vl-72b-instruct',
    'qwen3-vl-plus',
    'qvq-max',
    'qwen-omni-turbo',
    'glm-4v-plus',
    'glm-4.5v',
    'gemini-2.5-pro',
    'claude-sonnet-4',
    'llava-1.6',
    'pixtral-12b',
    'internvl2.5',
    'minicpm-v-2.6',
    'kimi-vl-a3b',
    'step-1v-8k',
    'doubao-1.5-vision-pro',
    'doubao-seed-1.6',
    'grok-2-vision',
    'llama-4-maverick',
    'moonshot-v1-8k-vision-preview',
  ]
  const no = [
    'deepseek-chat',
    'deepseek-reasoner',
    'qwen-max',
    'qwen-turbo',
    'glm-4-plus',
    'kimi-k2',
    'moonshot-v1-8k',
    'gpt-3.5-turbo',
    'yi-large',
    'baichuan4',
    '',
    'pro1',
  ]
  it.each(yes)('openai_compatible %s → 支持', (m) => expect(inferModelVision('openai_compatible', m)).toBe(true))
  it.each(no)('openai_compatible %s → 不支持', (m) => expect(inferModelVision('openai_compatible', m)).toBe(false))
  it('anthropic 一律支持；未知协议不支持', () => {
    expect(inferModelVision('anthropic', 'anything')).toBe(true)
    expect(inferModelVision('anthropic', '')).toBe(true)
    expect(inferModelVision('', 'gpt-4o')).toBe(false)
  })
})

describe('saveAiModel', () => {
  it('透传 vision（含 null 恢复推断）', async () => {
    const call = vi.fn().mockResolvedValue({})
    await saveAiModel({ call } as never, {
      provider: 'openai_compatible',
      baseUrl: 'https://x/v1',
      model: 'm',
      vision: null,
    })
    expect(call.mock.calls[0]?.[1]).toMatchObject({ vision: null })
  })
})
