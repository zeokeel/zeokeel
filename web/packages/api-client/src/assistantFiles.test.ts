import { describe, expect, it } from 'vitest'
import {
  attachAppsFrom,
  attachAssistantFile,
  attachableAppKeys,
  attachValueHint,
  fileFieldTargets,
  requestAssistantDownload,
  searchAttachRecords,
} from './assistantFiles.ts'
import type { ApiClient } from './client.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fakeClient(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call<T>(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>): Promise<T> {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args) as T
    },
  } as unknown as Pick<ApiClient, 'call'>
  return { client, calls }
}

describe('工作区文件下载与保存到记录（ADR-299～301）', () => {
  it('download：单个、多选、文件夹三种参数原样传递', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.file.download': () => ({
        url: '/agent/files/t',
        name: 'a.csv',
        bytes: 3,
        files: 1,
        zip: false,
        expiresAt: '2026-12-15T08:10:00Z',
      }),
    })
    const out = await requestAssistantDownload(client, { path: 'reports/a.csv' })
    await requestAssistantDownload(client, { paths: ['a', 'b'] })
    await requestAssistantDownload(client, { dir: 'reports' })
    expect(out.url).toBe('/agent/files/t')
    expect(calls.map((c) => c.args)).toEqual([{ path: 'reports/a.csv' }, { paths: ['a', 'b'] }, { dir: 'reports' }])
  })

  it('attach：带幂等键调用 platform.assistant.file.attach', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.file.attach': (a) => ({ ...a, fileId: 'f1', name: 'x.pdf', bytes: 1 }),
    })
    const input = { path: 'x.pdf', app: 'crm', object: 'contract', recordId: 'r1', field: 'files' }
    const out = await attachAssistantFile(client, input, { idempotencyKey: 'k' })
    expect(out.fileId).toBe('f1')
    expect(calls[0]).toMatchObject({
      cap: 'platform.assistant.file.attach',
      args: input,
      opts: { idempotencyKey: 'k' },
    })
  })

  it('fileFieldTargets：只列有可写附件字段的对象与字段', () => {
    const manifest = {
      objects: {
        contract: {
          title: '合同',
          titleField: 'name',
          schema: {
            type: 'object',
            properties: {
              name: { type: 'string', title: '名称', 'x-zeokeel-access': 'write' },
              files: { type: 'array', title: '合同附件', 'x-zeokeel-type': 'multifile', 'x-zeokeel-access': 'write' },
              scan: { type: 'string', title: '扫描件', 'x-zeokeel-type': 'file', 'x-zeokeel-access': 'read' },
              cover: { type: 'string', title: '封面', 'x-zeokeel-type': 'file', 'x-zeokeel-access': 'write' },
            },
          },
        },
        customer: {
          title: '客户',
          schema: { type: 'object', properties: { logo: { 'x-zeokeel-type': 'file', 'x-zeokeel-access': 'read' } } },
        },
      },
    }
    expect(fileFieldTargets(manifest)).toEqual([
      {
        object: 'contract',
        title: '合同',
        titleField: 'name',
        fields: [
          { name: 'files', title: '合同附件', multiple: true },
          { name: 'cover', title: '封面', multiple: false },
        ],
      },
    ])
    expect(fileFieldTargets(undefined)).toEqual([])
  })

  it('searchAttachRecords：按标题字段 contains 搜索，每次 20 条', async () => {
    const { client, calls } = fakeClient({
      'crm.contract.query': () => ({
        items: [
          { id: 'r1', name: '华东合同' },
          { id: 'r2', name: '' },
        ],
      }),
    })
    const out = await searchAttachRecords(client, 'crm', 'contract', 'name', '华东')
    expect(out).toEqual([
      { id: 'r1', title: '华东合同' },
      { id: 'r2', title: 'r2' },
    ])
    expect(calls[0]?.args).toEqual({
      fields: ['name'],
      limit: 20,
      filter: { field: 'name', op: 'contains', value: '华东' },
    })
    await searchAttachRecords(client, 'crm', 'contract', 'name', '  ')
    expect(calls[1]?.args).toEqual({ fields: ['name'], limit: 20 })
  })

  it('attachValueHint：单文件字段提示将替换', () => {
    expect(attachValueHint({ name: 'cover', title: '封面', multiple: false })).toBe('replace')
    expect(attachValueHint({ name: 'files', title: '附件', multiple: true })).toBe('append')
  })
})

describe('attachAppsFrom：只保留有可写附件字段的应用', () => {
  it('过滤无正式版访问权、无可写字段与清单未加载的应用', () => {
    const m = {
      objects: {
        contract: {
          title: '合同',
          schema: { properties: { files: { 'x-zeokeel-type': 'multifile', 'x-zeokeel-access': 'write' } } },
        },
      },
    }
    const apps = [
      { key: 'crm', name: '客户管理' },
      { key: 'hr', name: '人事' },
      { key: 'ops', name: '运维', myAccess: { prod: false } },
      { key: 'pending', name: '加载中' },
    ]
    const out = attachAppsFrom(apps, { crm: m, hr: { objects: {} }, ops: m })
    expect(out.map((a) => a.key)).toEqual(['crm'])
    expect(out[0]?.objects[0]?.fields[0]).toEqual({ name: 'files', title: 'files', multiple: true })
    expect(attachableAppKeys(apps)).toEqual(['crm', 'hr', 'pending'])
  })
})
