import { type SavedView, savedViewsFor, type UiManifest } from '@zeokeel/renderer'

export interface SavedViewRow {
  view: SavedView
  objectTitle: string
  baseViewTitle?: string
  /** 打开所基于的 View 或对象默认列表。 */
  link: string
}

const enc = encodeURIComponent

/** savedViewRows 列出 manifest 中当前用户的保存的视图（第 12.9 节）；对象已不可访问的不列出。 */
export function savedViewRows(app: string, m: UiManifest): SavedViewRow[] {
  const rows: SavedViewRow[] = []
  const objects = Object.entries(m.objects).sort(([a, x], [b, y]) =>
    (x.title ?? a).localeCompare(y.title ?? b, 'zh-CN'),
  )
  for (const [object, o] of objects) {
    const bases = new Set<string | undefined>([undefined])
    for (const v of m.savedViews ?? []) {
      const b = (v as { baseView?: unknown })?.baseView
      if (typeof b === 'string') bases.add(b)
    }
    const views = [...bases]
      .flatMap((b) => savedViewsFor(m.savedViews, object, b))
      .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'))
    for (const view of views) {
      const base = view.baseView ? m.views?.[view.baseView] : undefined
      rows.push({
        view,
        objectTitle: o.title ?? object,
        ...(base ? { baseViewTitle: base.title ?? view.baseView ?? '' } : {}),
        link: view.baseView ? `/a/${enc(app)}/views/${enc(view.baseView)}` : `/a/${enc(app)}/objects/${enc(object)}`,
      })
    }
  }
  return rows
}
