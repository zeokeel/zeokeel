import { createApiClient } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { conversationListQuery } from './aiworkHooks.ts'

const client = createApiClient({ transport: async () => new Response('{}') })

describe('会话列表查询按能力门控', () => {
  it('没有 platform.assistant.conversation.list 能力时不请求（工作室、管理后台、不能用助理的员工不报 404）', () => {
    expect(conversationListQuery(client, new Set(['crm.customer.query'])).enabled).toBe(false)
  })

  it('能力列表未就绪时先不请求', () => {
    expect(conversationListQuery(client, undefined).enabled).toBe(false)
  })

  it('有能力时请求', () => {
    expect(conversationListQuery(client, new Set(['platform.assistant.conversation.list'])).enabled).toBe(true)
  })
})
