import { describe, expect, it } from 'vitest'
import type { UiManifest } from './manifest.ts'
import { chunkIds, mergePrintHtml, PRINT_BATCH, PRINT_MAX_BYTES, printTemplatesFor } from './printing.ts'

const doc = (body: string, wm = '') =>
  `<!DOCTYPE html>\n<html lang="zh-CN"><head><meta charset="utf-8"><title>采购订单</title><style>\n@page { size: A4 portrait; }\n</style></head><body><div class="zk-doc">${body}</div>${wm}</body></html>\n`

describe('printTemplatesFor', () => {
  const m = {
    objects: {},
    printTemplates: {
      po: { id: 'prt_1', title: '采购订单', object: 'purchase_order', mode: 'record', paper: 'A4' },
      label: { title: '标签', object: 'asset', mode: 'list', paper: '60x40mm' },
      po2: { title: '送货单', object: 'purchase_order', mode: 'record' },
    },
  } as unknown as UiManifest
  it('单据（record）在前，再按标题排序', () => {
    const m2 = {
      objects: {},
      printTemplates: {
        z: { title: '甲标签', object: 'po', mode: 'list' },
        y: { title: '乙订单', object: 'po', mode: 'record' },
      },
    } as unknown as UiManifest
    expect(printTemplatesFor(m2, 'po').map((t) => t.name)).toEqual(['y', 'z'])
  })
  it('只返回该对象的模板，按标题排序', () => {
    expect(printTemplatesFor(m, 'purchase_order').map((t) => t.name)).toEqual(['po', 'po2'])
    expect(printTemplatesFor(m, 'nope')).toEqual([])
    expect(printTemplatesFor({ objects: {} } as UiManifest, 'asset')).toEqual([])
  })
})

describe('chunkIds', () => {
  it('按批大小切分并去重', () => {
    const ids = Array.from({ length: 120 }, (_, i) => `r${i}`)
    const out = chunkIds([...ids, 'r0'], PRINT_BATCH)
    expect(out.map((c) => c.length)).toEqual([50, 50, 20])
    expect(out.flat()).toEqual(ids)
  })
})

describe('mergePrintHtml', () => {
  it('一份时原样返回', () => {
    expect(mergePrintHtml([doc('<p>a</p>')], 'record')).toBe(doc('<p>a</p>'))
  })
  it('记录模式在批之间分页，只保留一份水印', () => {
    const wm = '<div class="zk-watermark" aria-hidden="true"><span>草稿</span></div>'
    const out = mergePrintHtml([doc('<p>a</p>', wm), doc('<p>b</p><div>x</div>', wm)], 'record')
    expect(out).toContain('<div class="zk-doc"><p>a</p><div class="zk-pagebreak"></div><p>b</p><div>x</div></div>')
    expect(out.match(/zk-watermark/g)).toHaveLength(1)
    expect(out.startsWith('<!DOCTYPE html>')).toBe(true)
  })
  it('清单模式直接拼接', () => {
    expect(mergePrintHtml([doc('<i>1</i>'), doc('<i>2</i>')], 'list')).toContain(
      '<div class="zk-doc"><i>1</i><i>2</i></div>',
    )
  })
  it('超过上限时报错', () => {
    const big = 'x'.repeat(PRINT_MAX_BYTES / 2 + 10)
    expect(() => mergePrintHtml([doc(big), doc(big)], 'record')).toThrow('tooLarge')
  })
})
