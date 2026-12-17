// 知识库界面的纯逻辑（第 22 章，ADR-355～358）。
import type { KbCompileStatus, KbGrant, KbPageBrief, KbSource } from '@zeokeel/api-client'
import type { StatusTone } from '@zeokeel/ui'

export function compileTone(status: KbCompileStatus | undefined): StatusTone {
  switch (status) {
    case 'queued':
    case 'running':
      return 'processing'
    case 'done':
      return 'success'
    case 'failed':
      return 'error'
  }
  return 'neutral'
}

export function sourceTone(status: KbSource['status']): StatusTone {
  switch (status) {
    case 'pending':
    case 'uploading':
      return 'warning'
    case 'compiled':
      return 'success'
    case 'failed':
      return 'error'
  }
  return 'neutral'
}

/** 默认打开的页面：总览页；没有总览时按路径排序的第一页。 */
export function defaultPage(pages: readonly KbPageBrief[]): string | undefined {
  if (pages.some((p) => p.path === 'index')) return 'index'
  return [...pages].sort((a, b) => a.path.localeCompare(b.path, 'zh-CN'))[0]?.path
}

export function grantKey(g: KbGrant): string {
  return g.type === 'all' ? 'all' : `${g.type}:${g.id}`
}

/** 追加一条授权（已存在则不变）。 */
export function mergeGrant(list: readonly KbGrant[], g: KbGrant): KbGrant[] {
  const k = grantKey(g)
  return list.some((x) => grantKey(x) === k) ? [...list] : [...list, g]
}

export function fileSizeText(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`
  return `${Math.round((bytes / 1024 / 1024) * 10) / 10} MB`
}

// 正文与整理记录的显示整理在 @zeokeel/api-client（手机端知识库页共用，ADR-370）
export { kbHumanText, tidyKbContent } from '@zeokeel/api-client'
