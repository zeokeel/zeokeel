import type { ApiClient } from '@zeokeel/api-client'
import type { UiManifest } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { matchScanned, scanKeyFields } from './scan.ts'

const m = {
  objects: {
    asset: {
      titleField: 'name',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string' },
          code: { type: 'string', 'x-zeokeel-type': 'autonumber', readOnly: true },
          sn: { type: 'string' },
        },
      },
    },
  },
} as unknown as UiManifest

function client(hits: Record<string, Array<Record<string, unknown>>>) {
  const calls: Array<{ cap: string; args: Record<string, unknown> }> = []
  const c = {
    call: async (cap: string, args: Record<string, unknown>) => {
      calls.push({ cap, args })
      const f = args.filter as { field: string }
      return { items: hits[f.field] ?? [], hasMore: false }
    },
  } as unknown as ApiClient
  return { c, calls }
}

describe('扫码匹配关联记录（ADR-098）', () => {
  it('业务编号字段：自动编号字段在前，再按标题', () => {
    expect(scanKeyFields(m, 'asset')).toEqual(['code', 'name'])
  })
  it('按业务编号精确匹配到一条', async () => {
    const { c, calls } = client({ code: [{ id: 'r1', name: '笔记本' }] })
    expect(await matchScanned(c, 'eam', m, { object: 'asset' }, 'AS-0001')).toEqual({ value: 'r1', label: '笔记本' })
    expect(calls[0]).toEqual({
      cap: 'eam.asset.query',
      args: { filter: { field: 'code', op: 'eq', value: 'AS-0001' }, fields: ['name'], limit: 2 },
    })
  })
  it('业务编号没有结果时按标题匹配；多条视为未匹配', async () => {
    expect(
      await matchScanned(client({ name: [{ id: 'r2', name: 'X' }] }).c, 'eam', m, { object: 'asset' }, 'X'),
    ).toEqual({ value: 'r2', label: 'X' })
    const many = client({ code: [{ id: 'a' }, { id: 'b' }], name: [{ id: 'c', name: 'Y' }] })
    expect(await matchScanned(many.c, 'eam', m, { object: 'asset' }, 'Y')).toBeUndefined()
  })
  it('扫到记录 ID（平台打印的二维码）时按 ID 匹配', async () => {
    const id = '0194d1e2-7a3b-7c4d-8e5f-0123456789ab'
    const { c, calls } = client({ id: [{ id, name: '笔记本' }] })
    expect(await matchScanned(c, 'eam', m, { object: 'asset' }, id)).toEqual({ value: id, label: '笔记本' })
    expect(calls[0]?.args.filter).toMatchObject({ field: 'id' })
  })
  it('级联条件一并带上', async () => {
    const { c, calls } = client({ code: [{ id: 'r1', name: 'A' }] })
    await matchScanned(c, 'eam', m, { object: 'asset', where: { site: 's1' } }, 'AS-1')
    expect(calls[0]?.args.filter).toEqual({
      and: [
        { field: 'code', op: 'eq', value: 'AS-1' },
        { field: 'site', op: 'eq', value: 's1' },
      ],
    })
  })
})
