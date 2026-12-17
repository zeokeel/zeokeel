import { describe, expect, it } from 'vitest'
import {
  AVATAR_PRESETS,
  avatarPresetKey,
  clearAgentMemory,
  createAgentMemory,
  deleteAgentMemory,
  getAgentProfile,
  listAgentMemory,
  memorySourceKey,
  setAdminPersona,
  updateAgentProfile,
} from './agentPersona.ts'
import type { createApiClient } from './client.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fakeClient(result: unknown = {}) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      return result
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

describe('agentPersona（ADR-256～259）', () => {
  it('人设读写调用对应能力，只传要改的项', async () => {
    const { client, calls } = fakeClient({ name: '小舟' })
    await getAgentProfile(client)
    await updateAgentProfile(client, { name: '阿福', memoryEnabled: false }, { idempotencyKey: 'k' })
    await setAdminPersona(client, { orgGuidelines: '不得对外发送客户数据' })
    expect(calls.map((c) => c.cap)).toEqual([
      'platform.agent.profile.get',
      'platform.agent.profile.update',
      'platform.agent.admin.persona.set',
    ])
    expect(calls[1]?.args).toEqual({ name: '阿福', memoryEnabled: false })
    expect(calls[1]?.opts).toEqual({ idempotencyKey: 'k' })
  })

  it('记忆增删查清除', async () => {
    const { client, calls } = fakeClient({ items: [], total: 0 })
    await listAgentMemory(client, { kind: 'long_term', query: '  华东 ' })
    await listAgentMemory(client, { kind: 'daily' })
    await createAgentMemory(client, { kind: 'fact', content: '我负责华东区' })
    await deleteAgentMemory(client, 'm1')
    await clearAgentMemory(client)
    expect(calls[0]?.args).toEqual({ kind: 'long_term', query: '华东', limit: 100 })
    expect(calls[1]?.args).toEqual({ kind: 'daily', limit: 100 })
    expect(calls.slice(2).map((c) => [c.cap, c.args])).toEqual([
      ['platform.agent.memory.create', { kind: 'fact', content: '我负责华东区' }],
      ['platform.agent.memory.delete', { id: 'm1' }],
      ['platform.agent.memory.clear', {}],
    ])
  })

  it('头像与来源归类', () => {
    expect(avatarPresetKey('preset:robot')).toBe('robot')
    expect(avatarPresetKey('preset:unknown')).toBeUndefined()
    expect(avatarPresetKey('data:image/png;base64,xx')).toBeUndefined()
    expect(avatarPresetKey('')).toBeUndefined()
    expect(AVATAR_PRESETS).toContain('compass')
    expect(memorySourceKey('external')).toBe('external')
    expect(memorySourceKey('conversation')).toBe('conversation')
    expect(memorySourceKey('whatever')).toBe('user')
  })
})
