import type { AssistantApi } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { AssistantPanel } from './AssistantPanel.tsx'
import { createAssistantStore } from './store.ts'
import { renderHtml, withState } from './testing.tsx'

const api = {} as AssistantApi

describe('AssistantPanel', () => {
  it('未配置时显示空状态', async () => {
    const store = createAssistantStore(api, 'crm')
    withState(store, { status: 'not_configured' })
    const html = await renderHtml(<AssistantPanel store={store} settingsHref="/admin/settings" />)
    expect(html).toContain('助手未配置')
    expect(html).not.toContain('textarea')
  })

  it('不可用时显示原因', async () => {
    const store = createAssistantStore(api, 'crm')
    withState(store, { status: 'unavailable', statusError: { code: 'forbidden', message: '无权限', retryable: false } })
    const html = await renderHtml(<AssistantPanel store={store} />)
    expect(html).toContain('助手暂不可用')
    expect(html).toContain('无权限')
  })

  it('就绪时显示新对话、会话历史与对话区', async () => {
    const store = createAssistantStore(api, 'crm')
    withState(store, { status: 'ready', conversations: [{ id: 'c1', title: '加字段', updatedAt: 'z' }] })
    const html = await renderHtml(<AssistantPanel store={store} />)
    expect(html).toContain('新对话')
    expect(html).toContain('会话历史')
    expect(html).toContain('textarea')
  })

  it('加载中显示骨架屏', async () => {
    const store = createAssistantStore(api, 'crm')
    withState(store, { status: 'loading' })
    expect(await renderHtml(<AssistantPanel store={store} />)).toContain('ant-skeleton')
  })
})
