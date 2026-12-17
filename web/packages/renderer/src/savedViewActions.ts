// 保存的视图的写入（规格第 12.9 节）：<app>.view.save / <app>.view.delete（仅界面暴露），完成后刷新 manifest。
import type { ApiClient, SavedViewSaveOutput } from '@zeokeel/api-client'
import { capabilityId } from './data.ts'
import { type SavedView, type SavedViewSpec, saveArgs } from './savedViews.ts'

export interface SavedViewActionsDeps {
  client: ApiClient
  app: string
  object: string
  baseView?: string
  /** 刷新 <app>.ui.manifest（保存的视图随它返回）。 */
  invalidate: () => Promise<void>
}

export interface SavedViewActions {
  saveAs(input: { name: string; spec: SavedViewSpec; isDefault?: boolean }): Promise<string>
  overwrite(view: SavedView, spec: SavedViewSpec): Promise<void>
  rename(view: SavedView, name: string): Promise<void>
  setDefault(view: SavedView, isDefault: boolean): Promise<void>
  remove(id: string): Promise<void>
}

export function savedViewActions(d: SavedViewActionsDeps): SavedViewActions {
  const opts = () => ({ idempotencyKey: crypto.randomUUID() })
  const save = async (args: Parameters<typeof saveArgs>[0]) => {
    const out = await d.client.call<SavedViewSaveOutput>(
      capabilityId(d.app, 'view', 'save'),
      saveArgs(args) as unknown as Record<string, unknown>,
      opts(),
    )
    await d.invalidate()
    return out?.id ?? args.id ?? ''
  }
  const update = (v: SavedView, patch: Partial<Pick<SavedView, 'name' | 'spec' | 'isDefault'>>) =>
    save({
      id: v.id,
      object: v.object,
      ...(v.baseView ? { baseView: v.baseView } : {}),
      name: patch.name ?? v.name,
      spec: patch.spec ?? v.spec,
      isDefault: patch.isDefault ?? v.isDefault,
    }).then(() => {})
  return {
    saveAs: (i) =>
      save({
        object: d.object,
        ...(d.baseView ? { baseView: d.baseView } : {}),
        name: i.name,
        spec: i.spec,
        ...(i.isDefault !== undefined ? { isDefault: i.isDefault } : {}),
      }),
    overwrite: (v, spec) => update(v, { spec }),
    rename: (v, name) => update(v, { name }),
    setDefault: (v, isDefault) => update(v, { isDefault }),
    remove: async (id) => {
      await d.client.call(capabilityId(d.app, 'view', 'delete'), { id }, opts())
      await d.invalidate()
    },
  }
}
