import { describe, expect, it } from 'vitest'
import { appImportInput, exportDownloads, exportFileChoices, readBundle, upgradeImportInput } from './appBundle.ts'

const enc = (s: string) => new TextEncoder().encode(s)
const v1 = (over: Record<string, unknown> = {}) =>
  JSON.stringify({
    format: 'zeokeel.app-bundle/v1',
    app: { key: 'crm', name: '客户管理' },
    apiGroup: 'acme.zeokeel.io',
    versionNo: 7,
    exportedAt: '2026-12-01T08:00:00Z',
    dsl: 'apiVersion: acme.zeokeel.io/v1\nkind: Application\nmetadata:\n  name: crm\n---\nkind: Object\nmetadata:\n  name: customer\n---\nkind: View\nmetadata:\n  name: list\n',
    ...over,
  })

describe('readBundle（导入前预检导出包，缺口 5，ADR-122）', () => {
  it('v1 导出包：读出来源应用、版本、导出时间与定义数量，content 为原文', () => {
    const r = readBundle(enc(v1()))
    expect(r).toEqual({
      kind: 'v1',
      content: v1(),
      app: { key: 'crm', name: '客户管理' },
      versionNo: 7,
      exportedAt: '2026-12-01T08:00:00Z',
      resources: 3,
    })
  })

  it('zstd 压缩的含数据导出包（v2）：界面不能直接上传', () => {
    expect(readBundle(new Uint8Array([0x28, 0xb5, 0x2f, 0xfd, 1, 2, 3]))).toEqual({ kind: 'data' })
  })

  it('不是导出包：非 JSON、格式标识不对、缺少定义', () => {
    expect(readBundle(enc('hello'))).toEqual({ kind: 'invalid', reason: 'notBundle' })
    expect(readBundle(enc(v1({ format: 'other' })))).toEqual({ kind: 'invalid', reason: 'notBundle' })
    expect(readBundle(enc(v1({ dsl: '' })))).toEqual({ kind: 'invalid', reason: 'notBundle' })
    expect(readBundle(new Uint8Array([0xff, 0xfe, 0x00]))).toEqual({ kind: 'invalid', reason: 'notBundle' })
  })

  it('超过 10 MiB 拒绝', () => {
    expect(readBundle(new Uint8Array(10 * 1024 * 1024 + 1))).toEqual({ kind: 'invalid', reason: 'tooLarge' })
  })
})

describe('exportDownloads（导出结果改为可下载文件）', () => {
  it('有 fileId 时可下载完整导出包（含数据与附件），有 content 时可下载只含定义的文件', () => {
    const d = exportDownloads('crm', {
      format: 'zeokeel.app-bundle/v2',
      versionNo: 3,
      bytes: 2048,
      fileId: 'crm/0193a5c0-0000-7000-8000-000000000001',
      content: '{"format":"zeokeel.app-bundle/v1"}',
    })
    expect(d.file).toEqual({ app: 'crm', fileId: '0193a5c0-0000-7000-8000-000000000001', bytes: 2048 })
    expect(d.definition).toEqual({ name: 'crm-v3.zeokeel.json', text: '{"format":"zeokeel.app-bundle/v1"}' })
  })

  it('只有 content（未启用附件存储）', () => {
    const d = exportDownloads('crm', { format: 'zeokeel.app-bundle/v1', versionNo: 1, bytes: 10, content: '{}' })
    expect(d.file).toBeUndefined()
    expect(d.definition?.name).toBe('crm-v1.zeokeel.json')
  })

  it('结果不是导出结果时什么都不给', () => {
    expect(exportDownloads('crm', null)).toEqual({})
    expect(exportDownloads('crm', { foo: 1 })).toEqual({})
  })
})

describe('exportFileChoices（从本人导出记录中选择导出包）', () => {
  it('只列出成功且有导出包的导出任务，新的在前；有文件时用文件（含数据），否则用定义文本', () => {
    const jobs = [
      {
        id: 'j1',
        queue: 'default',
        kind: 'app.export',
        app: 'crm',
        status: 'succeeded',
        createdAt: '2026-12-01T00:00:00Z',
        result: { format: 'zeokeel.app-bundle/v2', versionNo: 2, bytes: 100, fileId: 'crm/f1' },
      },
      {
        id: 'j2',
        queue: 'default',
        kind: 'app.export',
        app: 'crm',
        status: 'failed',
        createdAt: '2026-12-02T00:00:00Z',
        result: null,
      },
      {
        id: 'j3',
        queue: 'default',
        kind: 'app.export',
        app: 'hr',
        status: 'succeeded',
        createdAt: '2026-12-03T00:00:00Z',
        result: { format: 'zeokeel.app-bundle/v1', versionNo: 1, bytes: 10, content: '{}' },
      },
      {
        id: 'j4',
        queue: 'default',
        kind: 'app.export',
        app: 'hr',
        status: 'succeeded',
        createdAt: '2026-12-04T00:00:00Z',
        result: { format: 'zeokeel.app-bundle/v2', versionNo: 5, bytes: 300, fileId: 'hr/f4' },
      },
    ]
    expect(exportFileChoices(jobs)).toEqual([
      { jobId: 'j4', app: 'hr', versionNo: 5, bytes: 300, fileId: 'hr/f4', createdAt: '2026-12-04T00:00:00Z' },
      { jobId: 'j3', app: 'hr', versionNo: 1, bytes: 10, content: '{}', createdAt: '2026-12-03T00:00:00Z' },
      { jobId: 'j1', app: 'crm', versionNo: 2, bytes: 100, fileId: 'crm/f1', createdAt: '2026-12-01T00:00:00Z' },
    ])
  })
})

describe('appImportInput（platform.app.import 的输入）', () => {
  it('新建导入：key、name 去空白，content 与 fileId 二选一', () => {
    expect(appImportInput({ key: ' crm2 ', name: ' 客户 ' }, { content: '{}' })).toEqual({
      key: 'crm2',
      name: '客户',
      content: '{}',
    })
    expect(appImportInput({ key: 'crm2', name: '客户' }, { fileId: 'crm/f1' })).toEqual({
      key: 'crm2',
      name: '客户',
      fileId: 'crm/f1',
    })
  })
  it('升级导入：targetApp，不给 key / name；replaceDraft 只在为 true 时给出', () => {
    expect(upgradeImportInput('crm', '{}', false)).toEqual({ targetApp: 'crm', content: '{}' })
    expect(upgradeImportInput('crm', '{}', true)).toEqual({ targetApp: 'crm', content: '{}', replaceDraft: true })
  })
})
