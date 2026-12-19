import { describe, expect, it, vi } from 'vitest'
import {
  addAttachment,
  attachmentHints,
  compressedSize,
  imageNeedsCompress,
  isImageFile,
  jpgName,
  prepareUpload,
  textAfterSend,
  thumbnailDataUrl,
} from './attachments.ts'

const MB = 1024 * 1024

describe('输入框附件（ADR-431、432）', () => {
  it('识别图片', () => {
    expect(isImageFile('a.PNG', '')).toBe(true)
    expect(isImageFile('x', 'image/webp')).toBe(true)
    expect(isImageFile('a.pdf', 'application/pdf')).toBe(false)
    expect(isImageFile('a.svg', 'image/svg+xml')).toBe(false) // 不当作图片交给模型
  })
  it('超过 2 MB 或长边超过 4096 需要压缩', () => {
    expect(imageNeedsCompress(2 * MB, 100, 100)).toBe(false)
    expect(imageNeedsCompress(2 * MB + 1, 100, 100)).toBe(true)
    expect(imageNeedsCompress(10, 4097, 100)).toBe(true)
    expect(imageNeedsCompress(10, 4096, 4096)).toBe(false)
  })
  it('缩放到长边 ≤ 2048，保持比例；小图不放大', () => {
    expect(compressedSize(4000, 3000)).toEqual({ width: 2048, height: 1536 })
    expect(compressedSize(1000, 5000)).toEqual({ width: 410, height: 2048 })
    expect(compressedSize(800, 600)).toEqual({ width: 800, height: 600 })
  })
  it('压缩后改为 .jpg', () => {
    expect(jpgName('截图 1.png')).toBe('截图 1.jpg')
    expect(jpgName('noext')).toBe('noext.jpg')
  })
  it('最多 10 个附件', () => {
    let list: { id: string }[] = []
    for (let i = 0; i < 12; i++) list = addAttachment(list, { id: String(i) }).list
    expect(list).toHaveLength(10)
    expect(addAttachment(list, { id: 'x' }).full).toBe(true)
  })
  it('提示：看图时超过 5 张；不能看图时有图片', () => {
    const imgs = (n: number) => Array.from({ length: n }, () => ({ kind: 'image' as const }))
    expect(attachmentHints(imgs(6), true)).toEqual({ tooManyImages: true, noVision: false })
    expect(attachmentHints(imgs(5), true)).toEqual({ tooManyImages: false, noVision: false })
    expect(attachmentHints(imgs(1), false)).toEqual({ tooManyImages: false, noVision: true })
    expect(attachmentHints([{ kind: 'file' }], false)).toEqual({ tooManyImages: false, noVision: false })
    // 不知道（旧后端）时不提示
    expect(attachmentHints(imgs(1), undefined)).toEqual({ tooManyImages: false, noVision: false })
  })
  it('prepareUpload：普通文件超 2 MB 报 tooLarge；大图压缩后上传；压缩后仍超限报 tooLarge', async () => {
    const big = new File([new Uint8Array(3 * MB)], 'a.pdf', { type: 'application/pdf' })
    await expect(prepareUpload(big, { maxBytes: 2 * MB })).rejects.toMatchObject({ reason: 'tooLarge' })
    const img = new File([new Uint8Array(3 * MB)], 'a.png', { type: 'image/png' })
    const small = new File([new Uint8Array(100)], 'a.jpg', { type: 'image/jpeg' })
    const compress = vi.fn().mockResolvedValue(small)
    const measure = vi.fn().mockResolvedValue({ width: 5000, height: 3000 })
    const out = await prepareUpload(img, { maxBytes: 2 * MB, compress, measure })
    expect(out).toEqual({ file: small, compressed: true })
    expect(compress).toHaveBeenCalledWith(img, { width: 2048, height: 1229 })
    compress.mockResolvedValue(new File([new Uint8Array(3 * MB)], 'a.jpg'))
    await expect(prepareUpload(img, { maxBytes: 2 * MB, compress, measure })).rejects.toMatchObject({
      reason: 'tooLargeAfterCompress',
    })
    // 小图不压缩
    const tiny = new File([new Uint8Array(10)], 'b.png', { type: 'image/png' })
    measure.mockResolvedValue({ width: 100, height: 100 })
    expect(await prepareUpload(tiny, { maxBytes: 2 * MB, compress, measure })).toEqual({
      file: tiny,
      compressed: false,
    })
  })
})

describe('本地缩略图（站点 CSP 只允许 data: 图片，ADR-431）', () => {
  it('图片用 data: 地址；非图片、SVG 没有缩略图', () => {
    expect(thumbnailDataUrl('a.png', 'image/png', 'AAAA')).toBe('data:image/png;base64,AAAA')
    expect(thumbnailDataUrl('a.jpg', '', 'AAAA')).toBe('data:image/jpeg;base64,AAAA')
    expect(thumbnailDataUrl('a.svg', 'image/svg+xml', 'AAAA')).toBeUndefined()
    expect(thumbnailDataUrl('a.csv', 'text/csv', 'AAAA')).toBeUndefined()
  })
})

describe('发送后清空输入框（不吞掉发送期间新输入的文字）', () => {
  it('输入框仍是发出的文字时清空', () => {
    expect(textAfterSend('看看商机', '看看商机')).toBe('')
  })
  it('发送期间员工已经输入了下一句：保留', () => {
    expect(textAfterSend('写一份长报告', '看看商机')).toBe('写一份长报告')
  })
})
