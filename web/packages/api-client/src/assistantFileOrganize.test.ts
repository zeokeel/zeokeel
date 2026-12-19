import { describe, expect, it } from 'vitest'
import {
  attachmentNeedsChunked,
  beginAssistantUpload,
  localUploadResumeStore,
  mkdirAssistantFolder,
  moveAssistantFile,
  renameAssistantFile,
  uploadAssistantFileChunked,
  uploadComposerAttachment,
  uploadFingerprint,
  workspaceFolders,
} from './assistantFileOrganize.ts'
import type { createApiClient } from './client.ts'
import { ASSISTANT_UPLOAD_MAX_BYTES } from './personalAssistant.ts'

type Call = { cap: string; args: Record<string, unknown> | undefined; opts: Record<string, unknown> | undefined }

function fakeClient(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: Call[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>, opts?: Record<string, unknown>) {
      calls.push({ cap, args, opts })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

describe('工作区整理（ADR-477）', () => {
  it('新建文件夹 / 重命名 / 移动 调用对应能力并带幂等键', async () => {
    const { client, calls } = fakeClient({
      'platform.assistant.file.mkdir': (a) => ({ path: a?.path, created: true }),
      'platform.assistant.file.rename': (a) => ({ path: `uploads/${String(a?.name)}`, from: a?.path, kind: 'file' }),
      'platform.assistant.file.move': (a) => ({ path: `${String(a?.dir)}/a.md`, from: a?.path, kind: 'file' }),
    })
    expect(await mkdirAssistantFolder(client, 'reports/2026', { idempotencyKey: 'k1' })).toEqual({
      path: 'reports/2026',
      created: true,
    })
    expect((await renameAssistantFile(client, 'uploads/a.md', 'b.md')).path).toBe('uploads/b.md')
    expect((await moveAssistantFile(client, 'uploads/a.md', 'reports')).path).toBe('reports/a.md')
    expect(calls.map((c) => c.cap)).toEqual([
      'platform.assistant.file.mkdir',
      'platform.assistant.file.rename',
      'platform.assistant.file.move',
    ])
    expect(calls[0]?.opts).toEqual({ idempotencyKey: 'k1' })
    expect(calls[2]?.args).toEqual({ path: 'uploads/a.md', dir: 'reports' })
  })

  it('workspaceFolders 从文件路径推出所有上级文件夹（不含隐藏目录与文件自身所在的根）', () => {
    expect(
      workspaceFolders(['uploads/a.md', 'reports/2026/q1/b.xlsx', 'c.txt', '.zeokeel/work/x', 'reports/x.md']),
    ).toEqual(['reports', 'reports/2026', 'reports/2026/q1', 'uploads'])
  })
})

/** 模拟 tus 风格的上传端点：可在指定的 PATCH 次序上"断网"（只写入前一半）。 */
function fakeUploadServer(total: number, failOn: number[] = []) {
  let received = new Uint8Array(0)
  let patches = 0
  const log: string[] = []
  const fetchFn = async (url: string, init: RequestInit): Promise<Response> => {
    const method = init.method ?? 'GET'
    log.push(`${method} ${String(url)}`)
    const headers = new Headers(init.headers)
    if (method === 'HEAD') {
      return new Response(null, { status: 200, headers: { 'Upload-Offset': String(received.length) } })
    }
    patches++
    const off = Number(headers.get('Upload-Offset'))
    if (headers.get('Content-Type') !== 'application/offset+octet-stream') return new Response(null, { status: 415 })
    if (off !== received.length) {
      return new Response(null, { status: 409, headers: { 'Upload-Offset': String(received.length) } })
    }
    const body = new Uint8Array(await (init.body as Blob).arrayBuffer())
    if (failOn.includes(patches)) {
      // 只收到一半就断开
      const half = body.slice(0, Math.floor(body.length / 2))
      received = concat(received, half)
      throw new TypeError('Failed to fetch')
    }
    received = concat(received, body)
    return new Response(null, { status: 204, headers: { 'Upload-Offset': String(received.length) } })
  }
  return { fetchFn, log, received: () => received, total }
}

function concat(a: Uint8Array, b: Uint8Array) {
  const out = new Uint8Array(a.length + b.length)
  out.set(a)
  out.set(b, a.length)
  return out
}

describe('分片上传（ADR-477）', () => {
  const data = new Uint8Array(250).map((_, i) => i % 256)
  const file = new File([data], '大文件.bin')

  it('分片上传、断开后 HEAD 取回偏移续传、传完提交', async () => {
    const srv = fakeUploadServer(data.length, [2])
    const { client, calls } = fakeClient({
      'platform.assistant.file.upload.begin': () => ({
        uploadId: 'tok',
        url: '/agent/files/uploads/tok',
        bytes: data.length,
        offset: 0,
        chunkBytes: 100,
        maxBytes: 1 << 30,
        expiresAt: '2026-12-20T00:00:00Z',
      }),
      'platform.assistant.file.upload': (a) => ({ path: `uploads/${String(a?.name)}`, bytes: data.length }),
    })
    const progress: number[] = []
    const out = await uploadAssistantFileChunked(client, file, {
      transport: srv.fetchFn,
      sleep: async () => {},
      onProgress: (sent) => progress.push(sent),
      idempotencyKey: 'up-1',
    })
    expect(out.path).toBe('uploads/大文件.bin')
    expect(srv.received()).toEqual(data)
    expect(srv.log.filter((l) => l.startsWith('HEAD'))).toHaveLength(1)
    expect(progress.at(-1)).toBe(data.length)
    const commit = calls.find((c) => c.cap === 'platform.assistant.file.upload')
    expect(commit?.args).toEqual({ name: '大文件.bin', uploadId: 'tok' })
    expect(commit?.opts).toMatchObject({ idempotencyKey: 'up-1' })
    expect(calls[0]?.args).toEqual({ name: '大文件.bin', bytes: data.length })
  })

  it('连续失败超过重试次数时报错，不提交', async () => {
    const srv = fakeUploadServer(data.length, [1, 2, 3, 4, 5, 6, 7, 8])
    const { client, calls } = fakeClient({
      'platform.assistant.file.upload.begin': () => ({
        uploadId: 'tok',
        url: '/agent/files/uploads/tok',
        bytes: data.length,
        offset: 0,
        chunkBytes: 4,
        maxBytes: 1 << 30,
        expiresAt: '2026-12-20T00:00:00Z',
      }),
    })
    await expect(
      uploadAssistantFileChunked(client, file, {
        transport: srv.fetchFn,
        sleep: async () => {},
        retries: 2,
      }),
    ).rejects.toThrow()
    expect(calls.some((c) => c.cap === 'platform.assistant.file.upload')).toBe(false)
  })

  it('beginAssistantUpload 传 dir', async () => {
    const { client, calls } = fakeClient({ 'platform.assistant.file.upload.begin': () => ({}) })
    await beginAssistantUpload(client, { name: 'a.bin', bytes: 3, dir: 'reports' })
    expect(calls[0]?.args).toEqual({ name: 'a.bin', bytes: 3, dir: 'reports' })
  })
})

/** 内存版 Storage（localStorage 的替身）。 */
function memStorage(): Storage {
  const m = new Map<string, string>()
  return {
    get length() {
      return m.size
    },
    clear: () => m.clear(),
    getItem: (k) => m.get(k) ?? null,
    key: (i) => [...m.keys()][i] ?? null,
    removeItem: (k) => void m.delete(k),
    setItem: (k, v) => void m.set(k, String(v)),
  }
}

describe('刷新页面后续传（ADR-481）', () => {
  const data = new Uint8Array(250).map((_, i) => i % 256)
  const file = new File([data], '大文件.bin', { lastModified: 1_700_000_000_000 })
  const begin = () => ({
    uploadId: 'tok',
    url: '/agent/files/uploads/tok',
    bytes: data.length,
    offset: 0,
    chunkBytes: 100,
    maxBytes: 1 << 30,
    expiresAt: '2026-12-20T00:00:00Z',
  })
  const now = () => Date.parse('2026-12-19T00:00:00Z')

  it('文件指纹由名称、大小、修改时间与目标文件夹决定', () => {
    const a = uploadFingerprint(file)
    expect(a).toBe(uploadFingerprint(new File([data], '大文件.bin', { lastModified: 1_700_000_000_000 })))
    expect(a).not.toBe(uploadFingerprint(new File([data], '大文件.bin', { lastModified: 1 })))
    expect(a).not.toBe(uploadFingerprint(file, 'reports'))
    expect(a).not.toContain('大文件')
  })

  it('中断后（页面刷新）重新选择同一文件：HEAD 查偏移，从断点续传，不重新开始；提交后清除记录', async () => {
    const storage = memStorage()
    const store = localUploadResumeStore(storage, now)
    // 第一次：传到第 2 片时断网且放弃（重试 0 次），模拟页面刷新
    const srv = fakeUploadServer(data.length, [2])
    const first = fakeClient({ 'platform.assistant.file.upload.begin': begin })
    await expect(
      uploadAssistantFileChunked(first.client, file, {
        transport: srv.fetchFn,
        sleep: async () => {},
        retries: 0,
        resume: store,
      }),
    ).rejects.toThrow()
    expect(store.get(uploadFingerprint(file))?.uploadId).toBe('tok')
    const got = srv.received().length
    expect(got).toBeGreaterThan(0)

    // 刷新后：新的存储实例读同一 localStorage
    const again = fakeClient({
      'platform.assistant.file.upload': (a) => ({ path: `uploads/${String(a?.name)}`, bytes: data.length }),
    })
    const out = await uploadAssistantFileChunked(again.client, file, {
      transport: srv.fetchFn,
      sleep: async () => {},
      resume: localUploadResumeStore(storage, now),
    })
    expect(out.path).toBe('uploads/大文件.bin')
    expect(srv.received()).toEqual(data)
    expect(again.calls.map((c) => c.cap)).toEqual(['platform.assistant.file.upload'])
    expect(again.calls[0]?.args).toEqual({ name: '大文件.bin', uploadId: 'tok' })
    expect(localUploadResumeStore(storage, now).get(uploadFingerprint(file))).toBeUndefined()
  })

  it('记录的上传已失效（HEAD 404）时重新开始', async () => {
    const storage = memStorage()
    const store = localUploadResumeStore(storage, now)
    store.set(uploadFingerprint(file), {
      uploadId: 'old',
      url: '/agent/files/uploads/old',
      chunkBytes: 100,
      expiresAt: '2026-12-20T00:00:00Z',
    })
    const srv = fakeUploadServer(data.length)
    const transport = async (url: string, init: RequestInit) =>
      String(url).endsWith('/old') ? new Response(null, { status: 404 }) : srv.fetchFn(url, init)
    const { client, calls } = fakeClient({
      'platform.assistant.file.upload.begin': begin,
      'platform.assistant.file.upload': () => ({ path: 'uploads/大文件.bin', bytes: data.length }),
    })
    await uploadAssistantFileChunked(client, file, { transport, sleep: async () => {}, resume: store })
    expect(calls.map((c) => c.cap)).toEqual(['platform.assistant.file.upload.begin', 'platform.assistant.file.upload'])
    expect(srv.received()).toEqual(data)
  })

  it('过期（超过 24 小时或过了 expiresAt）的记录被清理；存储不可用时不报错', () => {
    const storage = memStorage()
    let t = now()
    const store = localUploadResumeStore(storage, () => t)
    store.set('a', { uploadId: 'a', url: '/u/a', chunkBytes: 1, expiresAt: '2026-12-25T00:00:00Z' })
    store.set('b', { uploadId: 'b', url: '/u/b', chunkBytes: 1, expiresAt: '2026-12-19T01:00:00Z' })
    t += 2 * 3600_000
    expect(store.get('b')).toBeUndefined()
    expect(store.get('a')?.uploadId).toBe('a')
    t += 25 * 3600_000
    store.set('c', { uploadId: 'c', url: '/u/c', chunkBytes: 1, expiresAt: '2026-12-25T00:00:00Z' })
    expect(store.get('a')).toBeUndefined()
    expect(Object.keys(JSON.parse(storage.getItem('zk.assistantUploads') ?? '{}'))).toEqual(['c'])

    const broken = {
      getItem: () => {
        throw new Error('blocked')
      },
      setItem: () => {
        throw new Error('blocked')
      },
      removeItem: () => {
        throw new Error('blocked')
      },
    } as unknown as Storage
    const s2 = localUploadResumeStore(broken, now)
    expect(() =>
      s2.set('x', { uploadId: 'x', url: '/u/x', chunkBytes: 1, expiresAt: '2026-12-25T00:00:00Z' }),
    ).not.toThrow()
    expect(s2.get('x')).toBeUndefined()
    expect(() => s2.delete('x')).not.toThrow()
  })
})

describe('输入框附件上传（ADR-481）', () => {
  it('不超过 2 MB 一次性上传；更大的走分片上传并记录续传', async () => {
    const small = new File([new Uint8Array(10)], 'a.txt')
    const { client, calls } = fakeClient({
      'platform.assistant.file.upload': (a) => ({ path: `uploads/${String(a?.name)}` }),
      'platform.assistant.file.upload.begin': () => ({
        uploadId: 'tok',
        url: '/agent/files/uploads/tok',
        bytes: 3 << 20,
        offset: 0,
        chunkBytes: 1 << 20,
        maxBytes: 1 << 30,
        expiresAt: '2026-12-20T00:00:00Z',
      }),
    })
    await uploadComposerAttachment(client, small, { contentBase64: 'AAAA', idempotencyKey: 'k' })
    expect(calls[0]).toMatchObject({
      cap: 'platform.assistant.file.upload',
      args: { name: 'a.txt', contentBase64: 'AAAA' },
    })

    const big = new File([new Uint8Array(3 << 20)], 'b.bin')
    const srv = fakeUploadServer(big.size)
    const storage = memStorage()
    await uploadComposerAttachment(client, big, {
      transport: srv.fetchFn,
      resume: localUploadResumeStore(storage, () => Date.parse('2026-12-19T00:00:00Z')),
    })
    expect(calls.slice(1).map((c) => c.cap)).toEqual([
      'platform.assistant.file.upload.begin',
      'platform.assistant.file.upload',
    ])
    expect(srv.received().length).toBe(big.size)
    expect(attachmentNeedsChunked(ASSISTANT_UPLOAD_MAX_BYTES)).toBe(false)
    expect(attachmentNeedsChunked(ASSISTANT_UPLOAD_MAX_BYTES + 1)).toBe(true)
  })
})
