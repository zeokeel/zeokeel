import type { AiChannelView, AiModelListOutput, AiModelView } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AiModelsView, type AiModelsViewProps } from './AiModelsCard.tsx'
import { routesDraft } from './aiModelList.ts'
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
  usedFor: ['personal', 'data', 'build', 'light'],
  channelKey: 'default',
}
const cheap: AiModelView = {
  key: 'm1a2b3c4d',
  title: '快速',
  provider: 'openai_compatible',
  baseUrl: 'https://api.deepseek.com/v1',
  model: 'deepseek-chat',
  apiKeySet: true,
  isDefault: false,
  priced: false,
  usedFor: ['routine'],
  channelKey: 'c0a1b2c3d',
}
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
const spare: AiChannelView = { ...ds, key: 'c9z8y7x6w', title: '备用', baseUrl: 'https://b.example/v1', models: 0 }
const price: BillingPrice = {
  modelId: 'qwen-max',
  inputPerMtok: 2,
  outputPerMtok: 6,
  currency: 'CNY',
  effectiveFrom: '2026-12-01T00:00:00Z',
}

function props(data: AiModelListOutput, p: Partial<AiModelsViewProps> = {}): AiModelsViewProps {
  return {
    data,
    prices: [price],
    draft: routesDraft(data),
    routesDirty: false,
    busy: false,
    onAddChannel: () => {},
    onEditChannel: () => {},
    onRemoveChannel: () => {},
    onAddModel: () => {},
    onEdit: () => {},
    onTest: () => {},
    onMakeDefault: () => {},
    onRemove: () => {},
    onSetPrice: () => {},
    onDraft: () => {},
    onSaveRoutes: () => {},
    ...p,
  }
}

const list = (
  models: AiModelView[],
  channels: AiChannelView[] = [dch],
  routes = {},
  lightAuto = false,
): AiModelListOutput => ({
  models,
  channels,
  routes,
  lightAuto,
  purposes: ['personal', 'data', 'build', 'routine', 'light'],
})

const count = (html: string, s: string) => html.split(s).length - 1

describe('"渠道与模型" 区块（ADR-491）', () => {
  it('只有默认渠道与默认模型：一张默认渠道卡片、一行模型，没有按用途选用', async () => {
    const html = await renderHtml(<AiModelsView {...props(list([def]))} />)
    expect(html).toContain('渠道与模型')
    expect(html).toContain('data-action="ai-channel-add"')
    expect(count(html, 'data-zk="ai-channel"')).toBe(1)
    expect(html).toContain('默认渠道')
    expect(html).toContain('https://llm.example.com/v1')
    expect(count(html, 'data-zk="ai-model-row"')).toBe(1)
    expect(html).not.toContain('data-zk="ai-model-routing"')
    // 默认渠道不能删除；默认模型可以编辑，不能删除、不能再设为默认
    expect(html).not.toContain('data-action="ai-channel-remove"')
    expect(html).toContain('data-action="ai-channel-edit"')
    expect(html).toContain('data-action="ai-model-add"')
    expect(html).toContain('data-action="ai-model-edit"')
    expect(html).not.toContain('data-action="ai-model-remove"')
    expect(html).not.toContain('data-action="ai-model-make-default"')
  })

  it('模型行显示价目（输入 / 输出每百万 tokens）与 "改价"；没有价目时显示 "还没有价目" 与 "设置价目"', async () => {
    const html = await renderHtml(<AiModelsView {...props(list([def, cheap], [dch, ds]))} />)
    expect(html).toMatch(/输入 [^<]*2\.00/)
    expect(html).toMatch(/输出 [^<]*6\.00/)
    expect(html).toContain('每百万 tokens')
    expect(html).toContain('还没有价目')
    expect(count(html, 'data-action="ai-model-set-price"')).toBe(2)
    expect(html).toContain('改价')
    expect(html).toContain('设置价目')
  })

  it('多个渠道：每个渠道一张卡片，模型挂在所属渠道下；没有名称的渠道显示主机名；有模型的渠道不能删', async () => {
    const html = await renderHtml(
      <AiModelsView {...props(list([def, cheap], [dch, ds, spare], { routine: cheap.key }))} />,
    )
    expect(count(html, 'data-zk="ai-channel"')).toBe(3)
    expect(html).toContain('api.deepseek.com')
    expect(html).toContain('备用')
    expect(count(html, 'data-zk="ai-model-row"')).toBe(2)
    // 渠道卡片内的模型
    const dsCard = html.slice(html.indexOf('data-key="c0a1b2c3d"'), html.indexOf('data-key="c9z8y7x6w"'))
    expect(dsCard).toContain('快速')
    expect(dsCard).toContain('deepseek-chat')
    expect(dsCard).toMatch(/data-action="ai-channel-remove"[^>]*disabled|disabled[^>]*data-action="ai-channel-remove"/)
    expect(dsCard).toContain('渠道下还有模型，先删除这些模型')
    const spareCard = html.slice(html.indexOf('data-key="c9z8y7x6w"'))
    expect(spareCard).toContain('还没有模型')
    expect(spareCard).toContain('data-action="ai-channel-remove"')
    expect(spareCard).not.toMatch(/data-action="ai-channel-remove"[^>]*disabled/)
    // 用途标签、默认标记、按用途选用
    expect(html).toContain('定时任务')
    expect(html).toContain('data-zk="ai-model-routing"')
    expect(count(html, 'data-action="ai-model-remove"')).toBe(1)
    expect(count(html, 'data-action="ai-model-make-default"')).toBe(1)
    expect(html).not.toContain('sk-')
  })

  it('价目列表读不到时按 priced 显示已定价 / 还没有价目', async () => {
    const { prices: _p, ...rest } = props(list([def, cheap], [dch, ds]))
    const html = await renderHtml(<AiModelsView {...rest} />)
    expect(html).toContain('已定价')
    expect(html).toContain('还没有价目')
  })

  it('英文文案', async () => {
    const html = await renderHtml(<AiModelsView {...props(list([def, cheap], [dch, ds]))} />, 'en-US')
    expect(html).toContain('Channels and models')
    expect(html).toContain('Default channel')
    expect(html).toContain('per million tokens')
  })
})
