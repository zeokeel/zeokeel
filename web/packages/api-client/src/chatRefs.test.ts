import { describe, expect, it } from 'vitest'
import type { createApiClient } from './client.ts'
import {
  CHAT_REFS_MAX,
  type ChatRef,
  chatRefKey,
  chatRefsForWire,
  personalChat,
  refTrigger,
  skillSlashSource,
  withRef,
} from './index.ts'

function fakeClient(result: unknown = {}) {
  const calls: { cap: string; args: Record<string, unknown> | undefined }[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>) {
      calls.push({ cap, args })
      return result
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

describe('输入框引用（ADR-346）', () => {
  const app: ChatRef = { type: 'app', app: 'crm', label: '客户关系管理' }
  const rec: ChatRef = { type: 'record', app: 'crm', object: 'customer', id: 'r1', label: '张三' }

  it('refTrigger：行首或空白后的 / @ #（排除邮箱、网址、话题中间）', () => {
    expect(refTrigger('@', 1)).toEqual({ char: '@', at: 0, query: '' })
    expect(refTrigger('看看 @张', 5)).toEqual({ char: '@', at: 3, query: '张' })
    expect(refTrigger('看#合同', 4)).toEqual({ char: '#', at: 1, query: '合同' })
    expect(refTrigger('/', 1)).toEqual({ char: '/', at: 0, query: '' })
    expect(refTrigger('a@b.com', 7)).toBeUndefined()
    expect(refTrigger('http://x', 8)).toBeUndefined()
    expect(refTrigger('看看 /报', 5)).toBeUndefined() // / 只在开头触发
    expect(refTrigger('@张 三', 5)).toBeUndefined() // 查询里有空格即结束
  })

  it('withRef 去重并限制条数；chatRefKey 唯一', () => {
    expect(withRef([app], app)).toEqual([app])
    expect(withRef([app], rec)).toEqual([app, rec])
    let list: ChatRef[] = []
    for (let i = 0; i < CHAT_REFS_MAX + 3; i++) list = withRef(list, { type: 'file', path: `f${i}`, label: `f${i}` })
    expect(list).toHaveLength(CHAT_REFS_MAX)
    expect(chatRefKey(app)).not.toBe(chatRefKey(rec))
  })

  it('personalChat 只在有引用时传 refs', async () => {
    const { client, calls } = fakeClient({ conversationId: 'c', taskId: 't', stream: true })
    await personalChat(client, { message: 'hi' })
    expect(calls[0]?.args).toEqual({ message: 'hi' })
    await personalChat(client, { message: 'hi', refs: [rec] })
    expect(calls[1]?.args).toEqual({ message: 'hi', refs: chatRefsForWire([rec]) })
  })

  it('skillSlashSource 读 "我的技能" 中对本人生效的技能（个人 + 团队，不含已停用）并按关键词过滤（ADR-336）', async () => {
    const { client, calls } = fakeClient({
      items: [
        { id: '1', name: 'weekly_report', title: '写周报', when: '写周报时', status: 'enabled', source: 'team' },
        { id: '2', name: 'personal-0123456789ab', title: '合同审核', when: '审合同', status: 'trial', source: 'mine' },
        { id: '3', name: 'old', title: '旧技能', when: 'x', status: 'disabled', source: 'mine' },
      ],
    })
    const all = await skillSlashSource(client, '')
    expect(calls[0]).toEqual({ cap: 'platform.skill.mine.list', args: {} })
    expect(all.map((s) => s.name)).toEqual(['weekly_report', 'personal-0123456789ab'])
    expect(all[1]?.description).toBe('审合同')
    expect((await skillSlashSource(client, '周报')).map((s) => s.name)).toEqual(['weekly_report'])
  })
})
