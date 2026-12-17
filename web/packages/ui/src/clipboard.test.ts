import { afterEach, describe, expect, it, vi } from 'vitest'
import { copyText } from './clipboard.ts'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function fakeDocument(exec: boolean | (() => boolean)) {
  const calls: string[] = []
  const ta = {
    value: '',
    style: {} as Record<string, string>,
    setAttribute: (k: string, v: string) => void calls.push(`set:${k}=${v}`),
    select: () => void calls.push('select'),
    remove: () => void calls.push('remove'),
  }
  const doc = {
    body: { appendChild: (el: unknown) => void calls.push(el === ta ? 'append' : 'append?') },
    createElement: (tag: string) => {
      calls.push(`create:${tag}`)
      return ta
    },
    execCommand: (cmd: string) => {
      calls.push(`exec:${cmd}`)
      return typeof exec === 'function' ? exec() : exec
    },
  }
  return { doc, calls, ta }
}

describe('copyText（剪贴板复制）', () => {
  it('优先使用 navigator.clipboard.writeText', async () => {
    const writeText = vi.fn(async (_t: string) => {})
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    const { doc, calls } = fakeDocument(true)
    vi.stubGlobal('document', doc)
    await expect(copyText('hello')).resolves.toBe(true)
    expect(writeText).toHaveBeenCalledWith('hello')
    expect(calls).toEqual([])
  })

  it('Clipboard API 失败时降级到 execCommand 复制', async () => {
    vi.stubGlobal('navigator', {
      clipboard: {
        writeText: vi.fn(async () => {
          throw new Error('denied')
        }),
      },
    })
    const { doc, calls, ta } = fakeDocument(true)
    vi.stubGlobal('document', doc)
    await expect(copyText('降级文本')).resolves.toBe(true)
    expect(calls).toEqual(['create:textarea', 'set:readonly=', 'append', 'select', 'exec:copy', 'remove'])
    expect(ta.value).toBe('降级文本')
    // 临时 textarea 放到屏幕外，避免页面闪动
    expect(ta.style.position).toBe('fixed')
    expect(ta.style.opacity).toBe('0')
  })

  it('execCommand 返回 false 或抛错时返回 false', async () => {
    vi.stubGlobal('navigator', {})
    const { doc } = fakeDocument(false)
    vi.stubGlobal('document', doc)
    await expect(copyText('x')).resolves.toBe(false)

    const { doc: docThrow } = fakeDocument(() => {
      throw new Error('not supported')
    })
    vi.stubGlobal('document', docThrow)
    await expect(copyText('x')).resolves.toBe(false)
  })

  it('SSR / 无 document 时返回 false 且不抛错', async () => {
    vi.stubGlobal('navigator', {})
    vi.stubGlobal('document', undefined)
    await expect(copyText('x')).resolves.toBe(false)
    vi.unstubAllGlobals()
    // Node 环境有 navigator 但没有 clipboard、没有 document
    await expect(copyText('x')).resolves.toBe(false)
  })
})
