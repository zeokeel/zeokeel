import { afterEach, describe, expect, it } from 'vitest'
import { createApiClient, type Transport } from './index.ts'
import { actAsStore, siteEnvFromPath, siteHeaders } from './site.ts'

function recorder(): { transport: Transport; headers: Headers[]; urls: string[] } {
  const headers: Headers[] = []
  const urls: string[] = []
  const transport: Transport = async (url, init) => {
    urls.push(url)
    headers.push(new Headers(init.headers))
    return new Response(JSON.stringify({ capabilities: [] }), { status: 200 })
  }
  return { transport, headers, urls }
}

afterEach(() => {
  actAsStore.clear()
})

describe('siteEnvFromPath', () => {
  it('按站点前缀判断环境与应用', () => {
    expect(siteEnvFromPath('/t/crm/objects/deal')).toEqual({ env: 'test', app: 'crm' })
    expect(siteEnvFromPath('/m/t/crm')).toEqual({ env: 'test', app: 'crm' })
    expect(siteEnvFromPath('/a/crm')).toEqual({ env: 'prod', app: 'crm' })
    expect(siteEnvFromPath('/m/a/crm/approvals')).toEqual({ env: 'prod', app: 'crm' })
    expect(siteEnvFromPath('/studio/crm')).toEqual({ env: 'prod' })
    expect(siteEnvFromPath('/tasks')).toEqual({ env: 'prod' })
    expect(siteEnvFromPath('/t/')).toEqual({ env: 'prod' })
  })
})

describe('siteHeaders', () => {
  it('测试版带 ZeoKeel-Env；角色视角只在测试版带', () => {
    expect(siteHeaders({ env: 'prod', app: 'crm' })).toEqual({})
    expect(siteHeaders({ env: 'test', app: 'crm' })).toEqual({ 'ZeoKeel-Env': 'test' })
    actAsStore.set('crm', 'sales')
    expect(siteHeaders({ env: 'test', app: 'crm' })).toEqual({ 'ZeoKeel-Env': 'test', 'ZeoKeel-Act-As': 'sales' })
    expect(siteHeaders({ env: 'prod', app: 'crm' })).toEqual({})
    // 其他应用的角色视角不影响本应用
    expect(siteHeaders({ env: 'test', app: 'oa' })).toEqual({ 'ZeoKeel-Env': 'test' })
    actAsStore.set('crm', undefined)
    expect(siteHeaders({ env: 'test', app: 'crm' })).toEqual({ 'ZeoKeel-Env': 'test' })
  })
})

describe('createApiClient 的站点环境', () => {
  it('site 选项决定请求头；capabilities 在测试版带 env=test', async () => {
    let path = '/t/crm/objects/deal'
    const { transport, headers, urls } = recorder()
    const client = createApiClient({ transport, site: () => siteEnvFromPath(path) })
    await client.call('crm.deal.query')
    expect(headers[0]?.get('ZeoKeel-Env')).toBe('test')
    await client.capabilities('crm')
    expect(urls[1]).toBe('/api/capabilities?app=crm&env=test')
    path = '/a/crm'
    await client.call('crm.deal.query')
    expect(headers[2]?.get('ZeoKeel-Env')).toBeNull()
    await client.capabilities('crm')
    expect(urls[3]).toBe('/api/capabilities?app=crm')
  })

  it('角色视角写入 ZeoKeel-Act-As', async () => {
    const { transport, headers } = recorder()
    const client = createApiClient({ transport, site: () => ({ env: 'test', app: 'crm' }) })
    actAsStore.set('crm', 'sales')
    await client.call('crm.deal.query')
    expect(headers[0]?.get('ZeoKeel-Act-As')).toBe('sales')
    // 平台能力只带环境，不带角色视角
    await client.call('platform.user.me')
    expect(headers[1]?.get('ZeoKeel-Env')).toBe('test')
    expect(headers[1]?.get('ZeoKeel-Act-As')).toBeNull()
    // 其他应用的能力不带角色视角
    await client.call('oa.leave.query')
    expect(headers[2]?.get('ZeoKeel-Act-As')).toBeNull()
    // 能力列表按应用
    await client.capabilities('crm')
    expect(headers[3]?.get('ZeoKeel-Act-As')).toBe('sales')
    // actAs: false：以管理员本人身份调用（例如列出可切换的角色）
    await client.call('crm.role.list', {}, { actAs: false })
    expect(headers[4]?.get('ZeoKeel-Env')).toBe('test')
    expect(headers[4]?.get('ZeoKeel-Act-As')).toBeNull()
  })

  it('默认按 location.pathname 判断', async () => {
    const { transport, headers } = recorder()
    const client = createApiClient({ transport })
    await client.call('crm.deal.query')
    // vitest 的 node 环境没有 location：视为正式版
    expect(headers[0]?.get('ZeoKeel-Env')).toBeNull()
  })
})

describe('actAsStore', () => {
  it('订阅变化', () => {
    const seen: (string | undefined)[] = []
    const off = actAsStore.subscribe(() => seen.push(actAsStore.get('crm')))
    actAsStore.set('crm', 'sales')
    actAsStore.set('crm', undefined)
    off()
    actAsStore.set('crm', 'x')
    expect(seen).toEqual(['sales', undefined])
  })
})
