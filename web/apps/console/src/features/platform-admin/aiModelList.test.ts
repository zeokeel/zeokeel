import type { AiModelListOutput, AiModelView } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { withModelChange } from './aiModel.ts'
import {
  emptyModelForm,
  modelFormErrors,
  modelFormFrom,
  modelLabel,
  modelSaveInput,
  modelTestInput,
  routesDraft,
  routesPayload,
  showRouting,
} from './aiModelList.ts'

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

describe('模型列表逻辑', () => {
  it('名称为空时显示模型名', () => {
    expect(modelLabel(def)).toBe('qwen-max')
    expect(modelLabel(cheap)).toBe('快速')
  })

  it('只有一个模型时不显示按用途选用', () => {
    expect(showRouting(list([def]))).toBe(false)
    expect(showRouting(list([def, cheap]))).toBe(true)
  })

  it('新增必须填写密钥；地址、模型名、输出上限、名称长度校验', () => {
    const f = emptyModelForm()
    expect(modelFormErrors(f)).toMatchObject({ baseUrl: 'required', model: 'required', apiKey: 'required' })
    const ok = { ...f, baseUrl: 'https://x/v1', model: 'm', apiKey: 'sk-1' }
    expect(modelFormErrors(ok)).toEqual({})
    expect(modelFormErrors({ ...ok, baseUrl: 'ftp://x' }).baseUrl).toBe('url')
    expect(modelFormErrors({ ...ok, maxOutputTokens: '100' }).maxOutputTokens).toBe('outputRange')
    expect(modelFormErrors({ ...ok, title: 'x'.repeat(41) }).title).toBe('tooLong')
  })

  it('编辑时不回显密钥，不替换密钥则不提交 apiKey', () => {
    const f = modelFormFrom(cheap)
    expect(f.apiKey).toBe('')
    expect(f.replaceKey).toBe(false)
    expect(f.maxOutputTokens).toBe('4096')
    expect(modelFormErrors(f)).toEqual({})
    const input = modelSaveInput({ ...f, title: ' 便宜 ', maxOutputTokens: '' }, cheap.key)
    expect(input).toEqual({
      key: 'm1a2b3c4d',
      title: '便宜',
      provider: 'openai_compatible',
      baseUrl: 'https://llm.example.com/v1',
      model: 'qwen-turbo',
      maxOutputTokens: null,
      contextWindow: null,
    })
    expect(modelSaveInput({ ...f, replaceKey: true, apiKey: 'sk-new' }, cheap.key).apiKey).toBe('sk-new')
  })

  it('测试连接：已保存的模型带 modelKey，未替换密钥时不带 apiKey', () => {
    expect(modelTestInput(modelFormFrom(cheap), cheap.key)).toEqual({
      modelKey: 'm1a2b3c4d',
      provider: 'openai_compatible',
      baseUrl: 'https://llm.example.com/v1',
      model: 'qwen-turbo',
    })
    const fresh = { ...emptyModelForm(), baseUrl: 'https://x/v1', model: 'm', apiKey: 'sk-1' }
    expect(modelTestInput(fresh)).toEqual({
      provider: 'openai_compatible',
      baseUrl: 'https://x/v1',
      model: 'm',
      apiKey: 'sk-1',
    })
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
    expect(modelSaveInput({ ...g, baseUrl: 'https://x/v1', apiKey: 'k' }).vision).toBe(true)
    const touched = withModelChange({ ...g, vision: false, visionTouched: true }, { model: 'gpt-4o-mini' })
    expect(touched.vision).toBe(false)
  })
  it('编辑：已设置的取保存值；推断值未改动时不提交（保持自动判断）', () => {
    const auto = modelFormFrom({ ...cheap, vision: false, visionAuto: true })
    expect(auto).toMatchObject({ vision: false, visionTouched: false })
    expect('vision' in modelSaveInput(auto, cheap.key)).toBe(false)
    const set = modelFormFrom({ ...cheap, vision: true, visionAuto: false })
    expect(set).toMatchObject({ vision: true, visionTouched: true })
    expect(modelSaveInput(set, cheap.key).vision).toBe(true)
  })
})
