import { describe, expect, it } from 'vitest'
import { appKeyProblem, sha256Hex, templateCategoryOrder } from './builder.ts'
import { createApiClient } from './client.ts'
import { actAsStore } from './site.ts'
import type { Transport } from './transport.ts'

describe('appKeyProblem', () => {
  it('格式：小写字母开头，小写字母与数字，2–24 个字符', () => {
    expect(appKeyProblem('crm')).toBeUndefined()
    expect(appKeyProblem('hr2')).toBeUndefined()
    expect(appKeyProblem('')).toBe('required')
    expect(appKeyProblem('a')).toBe('format')
    expect(appKeyProblem('2ab')).toBe('format')
    expect(appKeyProblem('ab_c')).toBe('format')
    expect(appKeyProblem('Abc')).toBe('format')
    expect(appKeyProblem('a'.repeat(25))).toBe('format')
  })
  it('保留名（第 00 章）', () => {
    for (const k of ['platform', 'zeokeel', 'public', 'pg', 'sys', 'app', 'admin', 'sql', 'bi']) {
      expect(appKeyProblem(k)).toBe('reserved')
    }
  })
})

describe('sha256Hex', () => {
  it('与后端 schema.TextHash 相同（UTF-8 的 sha256 十六进制）', async () => {
    expect(await sha256Hex('')).toBe('e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855')
    expect(await sha256Hex('中文')).toBe('72726d8818f693066ceb69afa364218b692e62ea92b385782363780f47529c21')
  })
})

describe('templateCategoryOrder', () => {
  it('按第 14.8.1 节分类表顺序', () => {
    expect(templateCategoryOrder).toEqual([
      'sales',
      'admin',
      'finance',
      'procurement',
      'hr',
      'it',
      'project',
      'quality',
    ])
  })
})

describe('CallOptions.env', () => {
  it("控制台中以 env: 'test' 调用测试版（例如邀请试用者 role.bind），不带角色视角", async () => {
    const headers: Headers[] = []
    const transport: Transport = async (_url, init) => {
      headers.push(new Headers(init.headers))
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } })
    }
    actAsStore.set('crm', 'sales')
    const client = createApiClient({ transport, site: () => ({ env: 'prod' }) })
    await client.call('crm.role.bind', {}, { env: 'test' })
    await client.call('crm.role.bind', {})
    expect(headers[0]?.get('ZeoKeel-Env')).toBe('test')
    expect(headers[0]?.get('ZeoKeel-Act-As')).toBeNull()
    expect(headers[1]?.get('ZeoKeel-Env')).toBeNull()
    actAsStore.clear()
  })
})
