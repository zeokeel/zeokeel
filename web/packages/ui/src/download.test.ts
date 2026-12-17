import { afterEach, describe, expect, it, vi } from 'vitest'
import { downloadBlob, downloadText } from './download.ts'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

function fakeBrowser() {
  const clicks: string[] = []
  const revoked: string[] = []
  const anchors: Array<{ href: string; download: string; style: Record<string, string> }> = []
  const doc = {
    body: { appendChild: vi.fn() },
    createElement: (tag: string) => {
      expect(tag).toBe('a')
      const a = {
        href: '',
        download: '',
        style: {} as Record<string, string>,
        click: () => void clicks.push(a.download),
        remove: vi.fn(),
      }
      anchors.push(a)
      return a
    },
  }
  const blobs: Blob[] = []
  const fakeURL = {
    createObjectURL: vi.fn((b: Blob) => {
      blobs.push(b)
      return `blob:mock/${blobs.length}`
    }),
    revokeObjectURL: vi.fn((u: string) => void revoked.push(u)),
  }
  return { doc, fakeURL, anchors, blobs, clicks, revoked }
}

describe('downloadBlob / downloadText', () => {
  it('SSR / 无 document 时安全跳过', () => {
    vi.stubGlobal('document', undefined)
    expect(() => downloadBlob('a.txt', new Blob(['x']))).not.toThrow()
    expect(() => downloadText('a.txt', 'x')).not.toThrow()
  })

  it('创建对象 URL、触发 <a download> 点击并延迟释放', () => {
    vi.useFakeTimers()
    const { doc, fakeURL, anchors, clicks, revoked } = fakeBrowser()
    vi.stubGlobal('document', doc)
    vi.stubGlobal('URL', fakeURL)
    downloadBlob('data.csv', new Blob(['a,b'], { type: 'text/csv' }))
    expect(anchors).toHaveLength(1)
    expect(anchors[0]).toMatchObject({ href: 'blob:mock/1', download: 'data.csv' })
    expect(anchors[0]?.style.display).toBe('none')
    expect(clicks).toEqual(['data.csv'])
    expect(doc.body.appendChild).toHaveBeenCalledTimes(1)
    expect(revoked).toEqual([])
    vi.advanceTimersByTime(0)
    expect(revoked).toEqual(['blob:mock/1'])
  })

  it('downloadText 用指定 MIME 包装文本', async () => {
    const { doc, fakeURL, blobs } = fakeBrowser()
    vi.stubGlobal('document', doc)
    vi.stubGlobal('URL', fakeURL)
    downloadText('report.md', '# 报告', 'text/markdown;charset=utf-8')
    expect(blobs).toHaveLength(1)
    expect(blobs[0]?.type).toBe('text/markdown;charset=utf-8')
    await expect(blobs[0]?.text()).resolves.toBe('# 报告')
  })
})
