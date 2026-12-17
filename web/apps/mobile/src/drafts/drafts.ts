// 表单草稿（ADR-098）：表单值防抖保存到本机，打开表单时提示恢复；提交成功后删除。登出时清空本人的草稿与队列。
import type { Keyed, LocalStore } from './store.ts'

/** 暂存在本机的照片（离线时拍照，尚未上传）：字段值中以 id 占位。 */
export interface LocalBlob {
  id: string
  field: string
  name: string
  blob: Blob
}

export interface Draft extends Keyed {
  user: string
  data: Record<string, unknown>
  blobs: LocalBlob[]
  savedAt: string
}

export async function saveDraft(
  s: LocalStore,
  key: string,
  user: string,
  data: Record<string, unknown>,
  at: Date,
  blobs: LocalBlob[] = [],
): Promise<void> {
  await s.put<Draft>('drafts', { key, user, data, blobs, savedAt: at.toISOString() })
}

export function loadDraft(s: LocalStore, key: string): Promise<Draft | undefined> {
  return s.get<Draft>('drafts', key)
}

export function removeDraft(s: LocalStore, key: string): Promise<void> {
  return s.delete('drafts', key)
}

/** clearUserData：删除该用户的全部草稿与离线队列（登出时）。 */
export async function clearUserData(s: LocalStore, user: string): Promise<void> {
  for (const name of ['drafts', 'queue'] as const) {
    const all = await s.list<Keyed & { user?: string }>(name)
    for (const v of all) if (v.user === user) await s.delete(name, v.key)
  }
}
