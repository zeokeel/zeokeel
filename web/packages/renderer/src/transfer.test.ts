import type { ApiClient } from '@zeokeel/api-client'
import { describe, expect, it, vi } from 'vitest'
import { fieldsOf } from './schema.ts'
import {
  asJobResult,
  BULK_MAX,
  bulkFields,
  bulkValues,
  exportArgs,
  failureLines,
  fileIdsOf,
  importMime,
  JobFailedError,
  jobPercent,
  mappingLines,
  previewKind,
  previewUrl,
  uploadImportFile,
  upsertCandidates,
  waitJob,
} from './transfer.ts'

describe('附件区块的纯逻辑（第 13.1.4、13.1.5 节）', () => {
  it('file / multifile 的值转为文件 ID 列表', () => {
    expect(fileIdsOf('f1')).toEqual(['f1'])
    expect(fileIdsOf(['f1', { id: 'f2' }, '', null])).toEqual(['f1', 'f2'])
    expect(fileIdsOf(undefined)).toEqual([])
  })
  it('只有常见图片与 PDF 可在页面内预览（不含 SVG）', () => {
    expect(previewKind('image/png')).toBe('image')
    expect(previewKind('IMAGE/PNG; charset=binary')).toBe('image')
    expect(previewKind('image/jpeg; charset=binary')).toBe('image')
    expect(previewKind('image/gif')).toBe('image')
    expect(previewKind('image/webp')).toBe('image')
    expect(previewKind('image/svg+xml')).toBeUndefined()
    expect(previewKind('application/pdf')).toBe('pdf')
    expect(previewKind('text/plain')).toBeUndefined()
    expect(previewKind('text/html')).toBeUndefined()
    expect(previewKind('application/xml')).toBeUndefined()
  })
  it('预览地址带下载令牌', () => {
    expect(previewUrl('/files/f1', 'tk')).toBe('/files/f1?token=tk')
    expect(previewUrl('/files/f1?a=1', 't k')).toBe('/files/f1?a=1&token=t%20k')
    expect(previewUrl('https://files.example.com/files/f1?x=1', 't+/=')).toBe(
      'https://files.example.com/files/f1?x=1&token=t%2B%2F%3D',
    )
  })
  it('file / multifile 字段值中的对象与数字被忽略', () => {
    expect(fileIdsOf(['f1', 'f2', 3, ''])).toEqual(['f1', 'f2'])
    expect(fileIdsOf(null)).toEqual([])
    expect(fileIdsOf({ id: 'f9' })).toEqual(['f9'])
  })
})

const fields = fieldsOf({
  type: 'object',
  properties: {
    name: { type: 'string', title: '名称', 'x-zeokeel-access': 'write' },
    stage: { type: 'string', title: '阶段', enum: ['a', 'b'], 'x-zeokeel-access': 'write' },
    owner: { type: 'string', format: 'uuid', title: '销售', 'x-zeokeel-type': 'user', 'x-zeokeel-access': 'write' },
    code: {
      type: 'string',
      title: '编号',
      readOnly: true,
      'x-zeokeel-type': 'autonumber',
      'x-zeokeel-access': 'write',
    },
    file: { type: 'string', format: 'uuid', title: '合同', 'x-zeokeel-type': 'file', 'x-zeokeel-access': 'write' },
    note: { type: 'string', title: '备注', 'x-zeokeel-access': 'read' },
  },
})

describe('任务轮询', () => {
  it('waitJob 轮询到成功，返回结果并报告进度', async () => {
    const seq = [
      { id: 'j', status: 'queued' },
      { id: 'j', status: 'running', progress: { done: 1, total: 4 } },
      { id: 'j', status: 'succeeded', result: { total: 4 } },
    ]
    const call = vi.fn(async () => seq.shift())
    const seen: string[] = []
    const j = await waitJob({ call } as unknown as ApiClient, 'crm', 'j', {
      intervalMs: 1,
      onUpdate: (x) => seen.push(x.status),
    })
    expect(j.result).toEqual({ total: 4 })
    expect(seen).toEqual(['queued', 'running', 'succeeded'])
    expect(call).toHaveBeenCalledWith('crm.job.get', { id: 'j' }, {})
  })

  it('任务失败时抛出 JobFailedError，消息为后端原因', async () => {
    const call = async () => ({ id: 'j', status: 'failed', lastError: '导入文件为空' })
    await expect(waitJob({ call } as unknown as ApiClient, 'crm', 'j', { intervalMs: 1 })).rejects.toThrow(
      new JobFailedError('导入文件为空', { id: 'j', status: 'failed', lastError: '导入文件为空' }),
    )
  })

  it('jobPercent：按 done / total，成功为 100，没有进度为 undefined', () => {
    expect(jobPercent({ status: 'running', progress: { done: 1, total: 3 } })).toBe(33)
    expect(jobPercent({ status: 'succeeded' })).toBe(100)
    expect(jobPercent({ status: 'queued' })).toBeUndefined()
    expect(jobPercent({ status: 'running', progress: { done: 0, total: 0 } })).toBeUndefined()
  })
})

describe('导入', () => {
  it('importMime 按扩展名判定，只接受 xlsx 与 csv', () => {
    expect(importMime('客户.XLSX')).toBe('application/vnd.openxmlformats-officedocument.spreadsheetml.sheet')
    expect(importMime('a.csv')).toBe('text/csv')
    expect(importMime('a.xls')).toBeUndefined()
  })

  it('uploadImportFile 以 purpose: import 上传（不带 field），再 PUT 内容', async () => {
    const call = vi.fn(async (..._a: unknown[]) => ({ fileId: 'f1', uploadUrl: '/files/crm/f1', uploadToken: 't' }))
    const upload = vi.fn(async () => {})
    const file = new File(['名称\n甲\n'], '客户.csv')
    const id = await uploadImportFile({ call, upload } as unknown as ApiClient, 'crm', 'customer', file)
    expect(id).toBe('f1')
    expect(call.mock.calls[0]?.[0]).toBe('crm.file.upload')
    expect(call.mock.calls[0]?.[1]).toEqual({
      object: 'customer',
      purpose: 'import',
      name: '客户.csv',
      size: file.size,
      mime: 'text/csv',
    })
    expect(upload).toHaveBeenCalledWith('/files/crm/f1', 't', file, undefined)
  })

  it('failureLines：每条字段错误一行，字段显示标题；没有字段错误时显示 message', () => {
    const r = asJobResult({
      total: 3,
      succeeded: 1,
      failed: [
        {
          row: 3,
          code: 'validation_failed',
          message: '销售：有 2 位人员都叫 “李四”',
          fieldErrors: [
            { field: 'owner', reason: 'FieldValueAmbiguous', message: '有 2 位人员都叫 “李四”，请改填用户名或邮箱' },
            { field: 'name', message: '必填' },
          ],
        },
        { row: 4, code: 'conflict', message: '名称 = 甲 匹配到多条记录' },
      ],
    })
    expect(failureLines(r, fields)).toEqual([
      { key: '0-0', row: 3, field: '销售', reason: '有 2 位人员都叫 “李四”，请改填用户名或邮箱' },
      { key: '0-1', row: 3, field: '名称', reason: '必填' },
      { key: '1', row: 4, field: '', reason: '名称 = 甲 匹配到多条记录' },
    ])
  })

  it('mappingLines：表头 → 字段标题，未对应的列为 undefined，空表头略去', () => {
    const r = asJobResult({ headers: ['名称', '销售', '其他', ''], mapping: { 名称: 'name', 销售: 'owner' } })
    expect(mappingLines(r, fields)).toEqual([
      { header: '名称', field: '名称' },
      { header: '销售', field: '销售' },
      { header: '其他', field: undefined },
    ])
  })

  it('asJobResult 容忍缺失字段', () => {
    expect(asJobResult(undefined)).toEqual({ total: 0, succeeded: 0, failed: [] })
  })

  it('upsertCandidates：可写的简单字段', () => {
    expect(upsertCandidates(fields).map((f) => f.name)).toEqual(['name'])
  })
})

describe('导出与批量', () => {
  it('exportArgs：格式、可见列、当前筛选与排序（最多 3 个）', () => {
    expect(exportArgs({ fields: ['name'], format: 'xlsx' })).toEqual({ format: 'xlsx', fields: ['name'] })
    const sort = [
      { field: 'a', dir: 'asc' as const },
      { field: 'b', dir: 'desc' as const },
      { field: 'c', dir: 'asc' as const },
      { field: 'd', dir: 'asc' as const },
    ]
    const f = { field: 'stage', op: 'eq', value: 'a' }
    expect(exportArgs({ fields: ['name', 'stage'], format: 'csv', filter: f, sort })).toEqual({
      format: 'csv',
      fields: ['name', 'stage'],
      filter: f,
      sort: sort.slice(0, 3),
    })
  })

  it('bulkFields：可写、非只读、非状态字段、非附件', () => {
    expect(bulkFields(fields, 'stage').map((f) => f.name)).toEqual(['name', 'owner'])
    expect(bulkFields(fields).map((f) => f.name)).toEqual(['name', 'stage', 'owner'])
  })

  it('bulkValues：只提交一个字段，空值清空为 null', () => {
    expect(bulkValues('stage', 'b')).toEqual({ stage: 'b' })
    expect(bulkValues('name', '')).toEqual({ name: null })
    expect(BULK_MAX).toBe(1000)
  })
})
