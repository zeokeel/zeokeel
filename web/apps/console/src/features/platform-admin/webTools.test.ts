import type { AssistantWebSettings } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { formFromWebSettings, savePayload, searchDraft, webToolsErrors } from './webTools.ts'

const view: AssistantWebSettings = {
  search: { enabled: false, provider: '', count: 5, timeoutSec: 10, apiKeySet: false, ready: false },
  fetch: { enabled: true, timeoutSec: 20, maxBytes: 5 * 1024 * 1024 },
}

describe('联网设置表单（ADR-271、272）', () => {
  it('从服务端视图得到表单；大小以 MB 显示', () => {
    const f = formFromWebSettings(view)
    expect(f).toMatchObject({
      searchEnabled: false,
      provider: '',
      count: 5,
      fetchEnabled: true,
      fetchTimeoutSec: 20,
      fetchMaxMB: 5,
    })
  })

  it('开启搜索时校验服务、地址、Key 与自定义映射', () => {
    const f = { ...formFromWebSettings(view), searchEnabled: true }
    expect(webToolsErrors(f, false).provider).toBe('required')
    expect(webToolsErrors({ ...f, provider: 'searxng' }, false).endpoint).toBe('required')
    expect(webToolsErrors({ ...f, provider: 'searxng', endpoint: 'ftp://x' }, false).endpoint).toBe('url')
    expect(webToolsErrors({ ...f, provider: 'searxng', endpoint: 'http://searx.intra:8080' }, false)).toEqual({})
    expect(webToolsErrors({ ...f, provider: 'bing' }, false).apiKey).toBe('required')
    expect(webToolsErrors({ ...f, provider: 'bing' }, true)).toEqual({})
    expect(webToolsErrors({ ...f, provider: 'bing', clearApiKey: true }, true).apiKey).toBe('required')
    expect(webToolsErrors({ ...f, provider: 'custom' }, false).custom).toBe('required')
    expect(webToolsErrors({ ...f, provider: 'searxng', endpoint: 'http://s', count: 30 }, false).count).toBe('range')
    // 关闭搜索时不校验搜索字段
    expect(webToolsErrors({ ...f, searchEnabled: false, provider: 'bing' }, false)).toEqual({})
    expect(webToolsErrors({ ...f, searchEnabled: false, fetchMaxMB: 0 }, false).fetchMaxMB).toBe('range')
  })

  it('保存内容：Key 只在填写时提交；非自定义服务不带映射', () => {
    const f = {
      ...formFromWebSettings(view),
      searchEnabled: true,
      provider: 'brave' as const,
      apiKey: ' bk-1 ',
      language: 'zh-hans',
      fetchMaxMB: 10,
    }
    const p = savePayload(f)
    expect(p).toEqual({
      search: {
        enabled: true,
        provider: 'brave',
        endpoint: '',
        count: 5,
        language: 'zh-hans',
        region: '',
        timeoutSec: 10,
      },
      fetch: { enabled: true, timeoutSec: 20, maxBytes: 10 * 1024 * 1024 },
      apiKey: 'bk-1',
    })
    expect(savePayload({ ...f, apiKey: '', clearApiKey: true })).toMatchObject({ clearApiKey: true })
    expect(savePayload({ ...f, apiKey: '' })).not.toHaveProperty('apiKey')
    const c = savePayload({
      ...f,
      provider: 'custom',
      custom: { ...f.custom, urlTemplate: 'http://x/?q={query}', resultsPath: 'r', titleField: 't', urlField: 'u' },
    })
    expect(c.search?.custom).toMatchObject({ urlTemplate: 'http://x/?q={query}', method: 'GET' })
    expect(searchDraft({ ...f, provider: 'searxng', endpoint: 'http://s' })).toMatchObject({
      provider: 'searxng',
      endpoint: 'http://s',
    })
  })
})

describe('模型自带搜索（ADR-477）', () => {
  it('只校验每次回复最多搜索次数；保存只提交服务与次数', () => {
    const f = { ...formFromWebSettings(view), searchEnabled: true, provider: 'model' as const }
    expect(f.maxUses).toBe(5)
    expect(webToolsErrors(f, false)).toEqual({})
    expect(webToolsErrors({ ...f, maxUses: 30 }, false).maxUses).toBe('range')
    expect(savePayload({ ...f, maxUses: 3, endpoint: 'http://x', apiKey: 'k' })).toEqual({
      search: { enabled: true, provider: 'model', maxUses: 3 },
      fetch: { enabled: true, timeoutSec: 20, maxBytes: 5 * 1024 * 1024 },
    })
    expect(formFromWebSettings({ ...view, search: { ...view.search, provider: 'model', maxUses: 8 } }).maxUses).toBe(8)
  })
})

describe('模型与计费页的保存按钮文案统一', () => {
  it('同一页的 "没有改动" 空态文案统一为「没有改动」（中英文）', async () => {
    const { webToolsEnUS, webToolsZhCN } = await import('./webToolsMessages.ts')
    const { aiModelsZhCN } = await import('./aiModelsMessages.ts')
    expect(aiModelsZhCN.aiModels.noChanges).toBe('没有改动')
    expect(webToolsZhCN.webTools.noChanges).toBe('没有改动')
    expect(webToolsEnUS.webTools.noChanges).toBe('No changes')
  })
})
