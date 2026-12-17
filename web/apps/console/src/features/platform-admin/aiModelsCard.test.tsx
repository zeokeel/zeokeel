import type { AiModelListOutput, AiModelView } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AiModelsView, type AiModelsViewProps } from './AiModelsCard.tsx'
import { routesDraft } from './aiModelList.ts'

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
}
const cheap: AiModelView = {
  key: 'm1a2b3c4d',
  title: '快速',
  provider: 'openai_compatible',
  baseUrl: 'https://llm.example.com/v1',
  model: 'qwen-turbo',
  apiKeySet: true,
  isDefault: false,
  priced: false,
  usedFor: ['routine'],
}

function props(data: AiModelListOutput, p: Partial<AiModelsViewProps> = {}): AiModelsViewProps {
  return {
    data,
    draft: routesDraft(data),
    routesDirty: false,
    busy: false,
    onAdd: () => {},
    onEdit: () => {},
    onTest: () => {},
    onMakeDefault: () => {},
    onRemove: () => {},
    onDraft: () => {},
    onSaveRoutes: () => {},
    ...p,
  }
}

const list = (models: AiModelView[], routes = {}, lightAuto = false): AiModelListOutput => ({
  models,
  routes,
  lightAuto,
  purposes: ['personal', 'data', 'build', 'routine', 'light'],
})

describe('"更多模型" 卡片', () => {
  it('只有默认模型：一句说明 + 添加模型，没有列表与按用途选用', async () => {
    const html = await renderHtml(<AiModelsView {...props(list([def]))} />)
    expect(html).toContain('目前所有 AI 功能都使用上面的默认模型')
    expect(html).toContain('data-action="ai-model-add"')
    expect(html).not.toContain('data-zk="ai-model-row"')
    expect(html).not.toContain('data-zk="ai-model-routing"')
  })

  it('多个模型：列出模型、默认标记、价目状态与用途，并显示按用途选用', async () => {
    const html = await renderHtml(<AiModelsView {...props(list([def, cheap], { routine: cheap.key }))} />)
    expect(html.match(/data-zk="ai-model-row"/g)?.length).toBe(2)
    expect(html).toContain('默认')
    expect(html).toContain('快速')
    expect(html).toContain('未定价')
    expect(html).toContain('/admin/models/billing?tab=prices&amp;model=qwen-turbo')
    expect(html).toContain('用于：定时任务')
    expect(html).toContain('data-zk="ai-model-routing"')
    expect(html).toContain('摘要、标题等轻任务')
    // 默认模型不能删除、不能再设为默认
    expect(html.match(/data-action="ai-model-remove"/g)?.length).toBe(1)
    expect(html.match(/data-action="ai-model-make-default"/g)?.length).toBe(1)
    // 密钥永不出现
    expect(html).not.toContain('sk-')
  })
})
