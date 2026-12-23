import type { AiChannelView, AiModelListOutput, AiModelView } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { withModelChange } from './aiModel.ts'
import {
  activePrice,
  asProvider,
  type ChannelGroup,
  channelFormErrors,
  channelFormFrom,
  channelGroups,
  channelName,
  channelSaveInput,
  defaultModelForm,
  defaultModelPayload,
  emptyChannelForm,
  emptyModelForm,
  modelFormErrors,
  modelFormFrom,
  modelLabel,
  modelSaveInput,
  modelTestInput,
  routesDraft,
  routesPayload,
  showRouting,
  testBase,
} from './aiModelList.ts'
import type { BillingPrice } from './billingLogic.ts'

const def: AiModelView = {
  key: 'default',
  title: '',
  provider: 'openai_compatible',
  baseUrl: 'https://llm.example.com/v1',
  model: 'qwen-max',
  apiKeySet: true,
  isDefault: true,
  priced: true,
  usedFor: ['personal', 'data', 'build', 'routine', 'light'],
}
const cheap: AiModelView = {
  key: 'm1a2b3c4d',
  title: '快速',
  provider: 'openai_compatible',
  baseUrl: 'https://llm.example.com/v1',
  model: 'qwen-turbo',
  maxOutputTokens: 4096,
  apiKeySet: true,
  isDefault: false,
  priced: false,
  usedFor: [],
}
const list = (models: AiModelView[], routes = {}, lightAuto = false): AiModelListOutput => ({
  models,
  routes,
  lightAuto,
  purposes: ['personal', 'data', 'build', 'routine', 'light'],
})

const dch: AiChannelView = {
  key: 'default',
  title: '',
  provider: 'openai_compatible',
  baseUrl: 'https://llm.example.com/v1',
  apiKeySet: true,
  isDefault: true,
  models: 1,
}
const ds: AiChannelView = {
  key: 'c0a1b2c3d',
  title: '',
  provider: 'openai_compatible',
  baseUrl: 'https://api.deepseek.com/v1',
  apiKeySet: true,
  isDefault: false,
  models: 1,
}
const empty: AiChannelView = { ...ds, key: 'c9z8y7x6w', title: '备用', baseUrl: 'https://b.example/v1', models: 0 }
const chList: AiModelListOutput = {
  ...list([def, { ...cheap, channelKey: 'c0a1b2c3d' }]),
  models: [
    { ...def, channelKey: 'default' },
    { ...cheap, channelKey: 'c0a1b2c3d' },
  ],
  channels: [dch, ds, empty],
}

describe('渠道（ADR-491）', () => {
  it('按渠道分组：默认渠道在前，模型挂到所属渠道下，空渠道保留', () => {
    const g = channelGroups(chList)
    expect(g.map((x) => x.channel.key)).toEqual(['default', 'c0a1b2c3d', 'c9z8y7x6w'])
    expect(g.map((x) => x.models.map((m) => m.key))).toEqual([['default'], ['m1a2b3c4d'], []])
  })

  it('旧后端没有 channels：只有一个默认渠道，全部模型都在其中', () => {
    const g = channelGroups(list([def, cheap]))
    expect(g).toHaveLength(1)
    expect(g[0]?.channel).toMatchObject({ key: 'default', isDefault: true, baseUrl: 'https://llm.example.com/v1' })
    expect(g[0]?.models).toHaveLength(2)
  })

  it('渠道名称：有名称用名称，没有时用服务地址的主机名；默认渠道由界面显示 "默认渠道"', () => {
    expect(channelName(ds)).toBe('api.deepseek.com')
    expect(channelName(empty)).toBe('备用')
    expect(channelName({ ...ds, baseUrl: 'not a url' })).toBe('not a url')
    expect(channelName(dch)).toBeUndefined()
  })

  it('渠道表单：新增必须填写地址与密钥；编辑不回显密钥，不替换则不提交 apiKey', () => {
    const f = emptyChannelForm()
    expect(channelFormErrors(f)).toEqual({ baseUrl: 'required', apiKey: 'required' })
    const ok = { ...f, title: ' DeepSeek ', baseUrl: ' https://api.deepseek.com/v1 ', apiKey: ' sk-1 ' }
    expect(channelFormErrors(ok)).toEqual({})
    expect(channelFormErrors({ ...ok, baseUrl: 'ftp://x' }).baseUrl).toBe('url')
    expect(channelFormErrors({ ...ok, title: 'x'.repeat(41) }).title).toBe('tooLong')
    expect(channelSaveInput(ok)).toEqual({
      title: 'DeepSeek',
      provider: 'openai_compatible',
      baseUrl: 'https://api.deepseek.com/v1',
      apiKey: 'sk-1',
    })
    const e = channelFormFrom(ds)
    expect(e).toMatchObject({ replaceKey: false, existing: true, apiKey: '' })
    expect(channelFormErrors(e)).toEqual({})
    expect(channelSaveInput(e, ds.key)).toEqual({
      key: 'c0a1b2c3d',
      title: '',
      provider: 'openai_compatible',
      baseUrl: 'https://api.deepseek.com/v1',
    })
    expect(channelFormErrors({ ...e, replaceKey: true }).apiKey).toBe('required')
    expect(channelSaveInput({ ...e, replaceKey: true, apiKey: 'sk-2' }, ds.key).apiKey).toBe('sk-2')
  })
})

describe('默认模型（assistant.* 设置）', () => {
  const saved = {
    provider: 'openai_compatible',
    baseUrl: 'https://llm.example.com/v1',
    model: 'qwen-max',
    maxTokensPerDay: 200000,
    hasApiKey: true,
  }
  it('编辑默认模型只提交模型名与参数的设置项，没有改动时为 undefined', () => {
    const f = defaultModelForm(saved)
    expect(f).toMatchObject({ model: 'qwen-max', maxOutputTokens: '', contextWindow: '', vision: false })
    expect(defaultModelPayload(f, saved)).toBeUndefined()
    expect(
      defaultModelPayload(
        { ...f, model: 'qwen-plus', maxOutputTokens: '8000', vision: true, visionTouched: true },
        saved,
      ),
    ).toEqual({
      values: {
        'assistant.model': 'qwen-plus',
        'assistant.max_output_tokens': 8000,
        'assistant.supports_vision': true,
      },
    })
    const s2 = { ...saved, maxOutputTokens: 4096, contextWindow: 64000, supportsVision: true }
    expect(defaultModelForm(s2)).toMatchObject({
      maxOutputTokens: '4096',
      contextWindow: '64000',
      vision: true,
      visionTouched: true,
    })
  })
})

describe('模型价目', () => {
  const price = (over: Partial<BillingPrice>): BillingPrice => ({
    modelId: 'qwen-max',
    inputPerMtok: 2,
    outputPerMtok: 6,
    currency: 'CNY',
    effectiveFrom: '2026-12-01T00:00:00Z',
    ...over,
  })
  it('取该模型名当前生效（没有结束时间）的最新价目', () => {
    const items = [
      price({ effectiveFrom: '2026-11-01T00:00:00Z', effectiveTo: '2026-12-01T00:00:00Z', inputPerMtok: 1 }),
      price({}),
      price({ modelId: 'qwen-turbo', inputPerMtok: 0.3 }),
    ]
    expect(activePrice(items, 'qwen-max')?.inputPerMtok).toBe(2)
    expect(activePrice(items, 'qwen-turbo')?.inputPerMtok).toBe(0.3)
    expect(activePrice(items, 'deepseek-chat')).toBeUndefined()
    expect(activePrice(undefined, 'qwen-max')).toBeUndefined()
  })
})

describe('模型列表逻辑', () => {
  it('名称为空时显示模型名', () => {
    expect(modelLabel(def)).toBe('qwen-max')
    expect(modelLabel(cheap)).toBe('快速')
  })

  it('只有一个模型时不显示按用途选用', () => {
    expect(showRouting(list([def]))).toBe(false)
    expect(showRouting(list([def, cheap]))).toBe(true)
  })

  it('模型表单只有名称、模型名与参数（接入方式取渠道）；名称、模型名、输出上限校验', () => {
    const f = emptyModelForm()
    expect(modelFormErrors(f)).toEqual({ model: 'required' })
    const ok = { ...f, model: 'm' }
    expect(modelFormErrors(ok)).toEqual({})
    expect(modelFormErrors({ ...ok, maxOutputTokens: '100' }).maxOutputTokens).toBe('outputRange')
    expect(modelFormErrors({ ...ok, title: 'x'.repeat(41) }).title).toBe('tooLong')
    expect(modelFormErrors({ ...ok, model: 'x'.repeat(201) }).model).toBe('tooLong')
  })

  it('保存：总是带 channelKey，不带 provider / baseUrl / apiKey', () => {
    const f = modelFormFrom(cheap)
    expect(f.maxOutputTokens).toBe('4096')
    expect(modelFormErrors(f)).toEqual({})
    const input = modelSaveInput({ ...f, title: ' 便宜 ', maxOutputTokens: '' }, 'c0a1b2c3d', cheap.key)
    expect(input).toEqual({
      key: 'm1a2b3c4d',
      channelKey: 'c0a1b2c3d',
      title: '便宜',
      model: 'qwen-turbo',
      maxOutputTokens: null,
      contextWindow: null,
      params: null,
    })
    expect(modelSaveInput({ ...emptyModelForm(), model: 'x' }, 'default')).toMatchObject({
      channelKey: 'default',
      model: 'x',
    })
  })

  it('测试连接：以某个已保存模型为底（省略的字段取它的），默认模型不带 modelKey', () => {
    expect(modelTestInput(modelFormFrom(cheap), cheap.key)).toEqual({
      modelKey: 'm1a2b3c4d',
      model: 'qwen-turbo',
      params: null,
    })
    expect(modelTestInput({ ...emptyModelForm(), model: 'm' })).toEqual({ model: 'm', params: null })
  })

  it('模型参数（ADR-520）：表单还原、保存与测试连接都带当前参数', () => {
    const f = modelFormFrom({ ...cheap, params: { temperature: 0.2 } })
    expect(f.params).toEqual([{ key: 'temperature', value: '0.2' }])
    expect(modelSaveInput(f, 'c0a1b2c3d', cheap.key).params).toEqual({ temperature: 0.2 })
    expect(modelTestInput(f, cheap.key).params).toEqual({ temperature: 0.2 })
    expect(modelFormErrors({ ...f, params: [{ key: 'messages', value: '[]' }] }).params).toBe('params')
    expect(modelFormErrors({ ...f, provider: 'openai_responses', params: [{ key: 'messages', value: '1' }] })).toEqual(
      {},
    )
    // Responses 协议的渠道
    expect(asProvider('openai_responses')).toBe('openai_responses')
    expect(asProvider('')).toBe('openai_compatible')
    expect(modelFormFrom({ ...cheap, provider: 'openai_responses' }).provider).toBe('openai_responses')
    expect(channelFormFrom({ ...(chList.channels?.[1] as AiChannelView), provider: 'openai_responses' }).provider).toBe(
      'openai_responses',
    )
  })

  it('默认模型的参数写 assistant.model_params；清空时写 {}', () => {
    const saved = { provider: 'openai_compatible', model: 'qwen-max', hasApiKey: true, modelParams: { top_p: 0.5 } }
    const f = defaultModelForm(saved)
    expect(f.params).toEqual([{ key: 'top_p', value: '0.5' }])
    expect(defaultModelPayload(f, saved)).toBeUndefined()
    expect(defaultModelPayload({ ...f, params: [{ key: 'top_p', value: '0.6' }] }, saved)).toEqual({
      values: { 'assistant.model_params': { top_p: 0.6 } },
    })
    expect(defaultModelPayload({ ...f, params: [] }, saved)).toEqual({ values: { 'assistant.model_params': {} } })
    // 键顺序不同（jsonb 按长度排序）不算改动
    const ordered = { ...saved, modelParams: { top_p: 0.5, reasoning: { effort: 'low', summary: 'auto' } } }
    expect(
      defaultModelPayload(
        {
          ...defaultModelForm(ordered),
          params: [
            { key: 'reasoning', value: '{"summary":"auto","effort":"low"}' },
            { key: 'top_p', value: '0.5' },
          ],
        },
        ordered,
      ),
    ).toBeUndefined()
    const none = { provider: 'openai_compatible', model: 'qwen-max', hasApiKey: true }
    expect(defaultModelPayload(defaultModelForm(none), none)).toBeUndefined()
  })

  it('测试连接的底：编辑用自己；新增在默认渠道用默认模型；其他渠道用渠道下第一个模型，没有模型时不能测试', () => {
    const groups = channelGroups(chList)
    const [dflt, ds, empty] = groups
    expect(testBase(dflt as ChannelGroup)).toEqual({ ok: true })
    expect(testBase(ds as ChannelGroup)).toEqual({ ok: true, key: 'm1a2b3c4d' })
    expect(testBase(ds as ChannelGroup, cheap)).toEqual({ ok: true, key: 'm1a2b3c4d' })
    expect(testBase(dflt as ChannelGroup, def)).toEqual({ ok: true })
    expect(testBase(empty as ChannelGroup)).toEqual({ ok: false })
  })

  it('按用途选用：空串表示默认模型，提交时去掉', () => {
    const d = routesDraft(list([def, cheap], { routine: 'm1a2b3c4d' }, true))
    expect(d).toEqual({
      routes: { personal: '', data: '', build: '', routine: 'm1a2b3c4d', light: '' },
      lightAuto: true,
    })
    expect(routesPayload(d)).toEqual({ routes: { routine: 'm1a2b3c4d' }, lightAuto: true })
  })
})

describe('支持读图开关（ADR-430）', () => {
  it('新建：随协议与模型名推断，管理员动过开关后不再跟随；保存时带上开关值', () => {
    const f = emptyModelForm()
    expect(f.vision).toBe(false)
    const g = withModelChange(f, { model: 'gpt-4o' })
    expect(g.vision).toBe(true)
    expect(modelSaveInput(g, 'default').vision).toBe(true)
    const touched = withModelChange({ ...g, vision: false, visionTouched: true }, { model: 'gpt-4o-mini' })
    expect(touched.vision).toBe(false)
  })
  it('新建：推断按渠道的协议（anthropic 渠道一律可读图）', () => {
    expect(withModelChange(emptyModelForm('anthropic'), { model: 'x' }).vision).toBe(true)
  })
  it('编辑：已设置的取保存值；推断值未改动时不提交（保持自动判断）', () => {
    const auto = modelFormFrom({ ...cheap, vision: false, visionAuto: true })
    expect(auto).toMatchObject({ vision: false, visionTouched: false })
    expect('vision' in modelSaveInput(auto, 'c0a1b2c3d', cheap.key)).toBe(false)
    const set = modelFormFrom({ ...cheap, vision: true, visionAuto: false })
    expect(set).toMatchObject({ vision: true, visionTouched: true })
    expect(modelSaveInput(set, 'c0a1b2c3d', cheap.key).vision).toBe(true)
  })
})
