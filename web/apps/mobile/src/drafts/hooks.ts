// 离线草稿与队列的 React 钩子（ADR-098）。
import type { ApiClient } from '@zeokeel/api-client'
import { capabilityId } from '@zeokeel/renderer'
import { useEffect, useRef, useState } from 'react'
import { type Draft, type LocalBlob, loadDraft, removeDraft, saveDraft } from './drafts.ts'
import { type QueueItem, queueFor, type Submitter } from './queue.ts'
import { localStore } from './store.ts'

/** 队列变化时在 window 上派发的事件（待提交入口据此刷新）。 */
export const QUEUE_CHANGED = 'zeokeel:queue-changed'
export const notifyQueueChanged = () => window.dispatchEvent(new Event(QUEUE_CHANGED))

/** useOnline：浏览器在线状态（online / offline 事件）。 */
export function useOnline(): boolean {
  const [online, setOnline] = useState(() => (typeof navigator === 'undefined' ? true : navigator.onLine))
  useEffect(() => {
    const on = () => setOnline(true)
    const off = () => setOnline(false)
    window.addEventListener('online', on)
    window.addEventListener('offline', off)
    return () => {
      window.removeEventListener('online', on)
      window.removeEventListener('offline', off)
    }
  }, [])
  return online
}

/** 草稿保存的防抖间隔。 */
export const DRAFT_DEBOUNCE_MS = 2000

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)

interface DraftInput {
  key: string
  user: string
  data: Record<string, unknown>
  initial: Record<string, unknown>
  blobs: LocalBlob[]
  enabled: boolean
}

/** saveLatest：保存当前表单值（与初始数据相同、已提交或未启用时不保存）。 */
function saveLatest(c: DraftInput, cleared: boolean): Promise<void> {
  if (!c.enabled || cleared || same(c.data, c.initial)) return Promise.resolve()
  return saveDraft(localStore(), c.key, c.user, c.data, new Date(), c.blobs).catch(() => {})
}

/**
 * useFormDraft：打开表单时读取草稿（与初始数据不同才提示恢复）；之后表单值变化 2 秒（防抖）保存一次。
 * saveNow 立即保存（离线提交编辑时），clear 删除（提交成功后）。
 */
export function useFormDraft(o: DraftInput) {
  const [pending, setPending] = useState<Draft | undefined>()
  const latest = useRef(o)
  latest.current = o
  const cleared = useRef(false)
  useEffect(() => {
    if (!o.enabled) return
    let live = true
    loadDraft(localStore(), o.key)
      .then((d) => {
        if (live && d && !same(d.data, latest.current.initial)) setPending(d)
      })
      .catch(() => {})
    return () => {
      live = false
    }
  }, [o.key, o.enabled])
  const save = () => saveLatest(latest.current, cleared.current)
  const dataKey = JSON.stringify(o.data)
  useEffect(() => {
    if (!o.enabled || dataKey === JSON.stringify(latest.current.initial)) return
    const t = setTimeout(() => void saveLatest(latest.current, cleared.current), DRAFT_DEBOUNCE_MS)
    return () => clearTimeout(t)
  }, [dataKey, o.enabled])
  return {
    pending,
    dismiss: () => {
      setPending(undefined)
      void removeDraft(localStore(), o.key).catch(() => {})
    },
    accept: () => {
      const d = pending
      setPending(undefined)
      return d
    },
    saveNow: save,
    clear: async () => {
      cleared.current = true
      await removeDraft(localStore(), o.key).catch(() => {})
    },
  }
}

/** usePendingQueue：该用户的队列条目（队列变化时刷新）。 */
export function usePendingQueue(user: string | undefined): QueueItem[] {
  const [items, setItems] = useState<QueueItem[]>([])
  useEffect(() => {
    if (!user) return
    let live = true
    const load = () =>
      void queueFor(localStore(), user)
        .then((q) => live && setItems(q))
        .catch(() => {})
    load()
    window.addEventListener(QUEUE_CHANGED, load)
    return () => {
      live = false
      window.removeEventListener(QUEUE_CHANGED, load)
    }
  }, [user])
  return items
}

/** apiSubmitter：以 api-client 提交队列条目（附件先经 <app>.file.upload 取得上传地址再上传）。 */
export function apiSubmitter(client: ApiClient): Submitter {
  return {
    async upload(app, env, object, field, file) {
      const r = await client.call<{ fileId: string; uploadUrl: string; uploadToken: string }>(
        capabilityId(app, 'file', 'upload'),
        { object, field, name: file.name, size: file.size, mime: file.type || 'application/octet-stream' },
        { idempotencyKey: crypto.randomUUID(), env },
      )
      await client.upload(r.uploadUrl, r.uploadToken, file)
      return r.fileId
    },
    create: (app, env, object, args, idempotencyKey) =>
      client.call(capabilityId(app, object, 'create'), args, { idempotencyKey, env }),
  }
}
