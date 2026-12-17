import { ApiError } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  enqueue,
  flushQueue,
  isNetworkError,
  MAX_QUEUE_BYTES,
  type QueueItem,
  queueFor,
  type Submitter,
} from './queue.ts'
import { memoryStore } from './store.ts'

const at = new Date('2026-12-12T08:00:00Z')
const base = (over: Partial<QueueItem> = {}): Omit<QueueItem, 'key' | 'status' | 'createdAt'> => ({
  user: 'u1',
  env: 'prod',
  app: 'crm',
  object: 'visit',
  title: '拜访',
  args: { name: '甲' },
  blobs: [],
  ...over,
})
const netErr = () => new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true })

function fake(results: Array<'ok' | 'net' | 'invalid'>) {
  const calls: Array<{ cap: string; args: Record<string, unknown>; key: string }> = []
  const uploads: string[] = []
  const s: Submitter = {
    upload: async (_app, _env, _object, field, file) => {
      uploads.push(`${field}:${file.name}`)
      return `srv-${uploads.length}`
    },
    create: async (app, env, object, args, key) => {
      calls.push({ cap: `${app}.${object}.create@${env}`, args, key })
      const r = results.shift() ?? 'ok'
      if (r === 'net') throw netErr()
      if (r === 'invalid')
        throw new ApiError(422, {
          code: 'validation_failed',
          message: '校验失败',
          retryable: false,
          fieldErrors: [{ field: 'name', reason: 'FieldValueRequired', message: '名称必填' }],
        })
      return { id: 'r1' }
    },
  }
  return { s, calls, uploads }
}

describe('离线新建队列（ADR-098）', () => {
  it('入队生成幂等键，状态为等待联网', async () => {
    const st = memoryStore()
    const it1 = await enqueue(st, base(), at)
    expect(it1.key).toMatch(/^[0-9a-f-]{36}$/)
    expect(it1.status).toBe('waiting')
    expect((await queueFor(st, 'u1')).length).toBe(1)
    expect((await queueFor(st, 'u2')).length).toBe(0)
  })

  it('按入队顺序提交，成功后移出队列；幂等键随请求发送', async () => {
    const st = memoryStore()
    const a = await enqueue(st, base({ args: { name: 'A' } }), at)
    await enqueue(st, base({ args: { name: 'B' } }), new Date(at.getTime() + 1000))
    const f = fake(['ok', 'ok'])
    expect(await flushQueue(st, 'u1', f.s)).toEqual({ submitted: 1 + 1, failed: 0, waiting: 0 })
    expect(f.calls.map((c) => c.args.name)).toEqual(['A', 'B'])
    expect(f.calls[0]?.key).toBe(a.key)
    expect(f.calls[0]?.cap).toBe('crm.visit.create@prod')
    expect(await queueFor(st, 'u1')).toEqual([])
  })

  it('网络仍不可用时停止并保留', async () => {
    const st = memoryStore()
    await enqueue(st, base(), at)
    await enqueue(st, base(), new Date(at.getTime() + 1))
    const f = fake(['net'])
    expect(await flushQueue(st, 'u1', f.s)).toEqual({ submitted: 0, failed: 0, waiting: 2 })
    expect(f.calls.length).toBe(1)
  })

  it('校验失败的条目留在待处理中，记录错误，继续提交后面的', async () => {
    const st = memoryStore()
    await enqueue(st, base({ args: { name: '' } }), at)
    await enqueue(st, base({ args: { name: 'B' } }), new Date(at.getTime() + 1))
    const f = fake(['invalid', 'ok'])
    expect(await flushQueue(st, 'u1', f.s)).toEqual({ submitted: 1, failed: 1, waiting: 0 })
    const left = await queueFor(st, 'u1')
    expect(left.length).toBe(1)
    expect(left[0]?.status).toBe('failed')
    expect(left[0]?.error).toContain('名称必填')
    // 需要修改的条目不再自动重试
    const g = fake([])
    expect(await flushQueue(st, 'u1', g.s)).toEqual({ submitted: 0, failed: 1, waiting: 0 })
    expect(g.calls.length).toBe(0)
  })

  it('暂存的照片先上传，再以服务端文件 ID 替换字段中的占位值', async () => {
    const st = memoryStore()
    const blob = new Blob(['x'], { type: 'image/jpeg' })
    await enqueue(
      st,
      base({
        args: { name: 'A', photo: 'b1', photos: ['b2', 'srv-old'] },
        blobs: [
          { id: 'b1', field: 'photo', name: 'p1.jpg', blob },
          { id: 'b2', field: 'photos', name: 'p2.jpg', blob },
        ],
      }),
      at,
    )
    const f = fake(['ok'])
    await flushQueue(st, 'u1', f.s)
    expect(f.uploads).toEqual(['photo:p1.jpg', 'photos:p2.jpg'])
    expect(f.calls[0]?.args).toEqual({ name: 'A', photo: 'srv-1', photos: ['srv-2', 'srv-old'] })
  })

  it('照片上传后提交断网：已上传的照片不重复上传', async () => {
    const st = memoryStore()
    const blob = new Blob(['x'], { type: 'image/jpeg' })
    await enqueue(st, base({ args: { photo: 'b1' }, blobs: [{ id: 'b1', field: 'photo', name: 'p.jpg', blob }] }), at)
    const f = fake(['net'])
    await flushQueue(st, 'u1', f.s)
    const g = fake(['ok'])
    await flushQueue(st, 'u1', g.s)
    expect(g.uploads).toEqual([])
    expect(g.calls[0]?.args).toEqual({ photo: 'srv-1' })
  })

  it('暂存总量超过 50 MB 时拒绝入队', async () => {
    const st = memoryStore()
    const big = { size: MAX_QUEUE_BYTES } as Blob
    await expect(
      enqueue(st, base({ blobs: [{ id: 'b', field: 'p', name: 'p.jpg', blob: big }] }), at),
    ).resolves.toBeTruthy()
    await expect(
      enqueue(st, base({ blobs: [{ id: 'c', field: 'p', name: 'p.jpg', blob: { size: 1 } as Blob }] }), at),
    ).rejects.toThrow('quota')
  })

  it('isNetworkError：只有连接失败（状态 0）算网络错误', () => {
    expect(isNetworkError(netErr())).toBe(true)
    expect(isNetworkError(new ApiError(500, { code: 'internal', message: 'x', retryable: true }))).toBe(false)
    expect(isNetworkError(new TypeError('Failed to fetch'))).toBe(true)
  })
})
