// 接入表格的保存的视图（规格第 12.9 节）：从 <app>.ui.manifest 读取当前用户的保存的视图，
// 选择、另存为、覆盖、设为默认、删除。表格容器以受控方式接入：
//   <SavedViewsControl app object baseView schema current={表格状态} onApply={(s) => 写回表格状态} />
// 默认视图由容器在初始化表格状态时应用（defaultSavedView + fromSpec）。
import { useQueryClient } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { useApiClient, useManifest } from './context.tsx'
import { SavedViewBar } from './SavedViewBar.tsx'
import { savedViewActions } from './savedViewActions.ts'
import {
  defaultSavedView,
  fromSpec,
  isDirty,
  type SavedView,
  savedViewsFor,
  type TableState,
  toSpec,
  validateSavedView,
} from './savedViews.ts'
import type { ObjectSchema } from './schema.ts'

/** useSavedViews：对象（及所基于的 View）上的保存的视图与写入操作。 */
export function useSavedViews(app: string, object: string, baseView?: string) {
  const client = useApiClient()
  const qc = useQueryClient()
  const manifest = useManifest(app)
  const all = manifest.data?.savedViews
  const views = useMemo(() => savedViewsFor(all, object, baseView), [all, object, baseView])
  const actions = useMemo(
    () =>
      savedViewActions({
        client,
        app,
        object,
        ...(baseView ? { baseView } : {}),
        invalidate: () => qc.invalidateQueries({ queryKey: ['manifest', app] }),
      }),
    [client, app, object, baseView, qc],
  )
  return { views, actions }
}

export interface SavedViewsControlProps {
  app: string
  object: string
  baseView?: string
  schema: ObjectSchema
  /** 当前表格状态（字段名）。 */
  current: TableState
  /** 应用保存的视图；undefined 表示回到 View 本身（或对象默认列表）的状态。 */
  onApply: (state: TableState | undefined) => void
}

export function SavedViewsControl({ app, object, baseView, schema, current, onApply }: SavedViewsControlProps) {
  const { views, actions } = useSavedViews(app, object, baseView)
  const [activeId, setActiveId] = useState<string | undefined>(() => defaultSavedView(views)?.id)
  // 默认视图由表格容器在初始化时应用（同步，无闪烁）；这里只同步选中项与失效提示
  const [invalid, setInvalid] = useState(() => {
    const d = defaultSavedView(views)
    return d ? fromSpec(d.spec, schema).invalid : false
  })
  const active: SavedView | undefined = views.find((v) => v.id === activeId)

  const apply = (v: SavedView | undefined) => {
    if (!v) {
      setInvalid(false)
      onApply(undefined)
      return
    }
    const r = fromSpec(v.spec, schema)
    setInvalid(r.invalid)
    onApply(r.state)
  }

  return (
    <SavedViewBar
      views={views}
      {...(activeId ? { activeId } : {})}
      dirty={active ? isDirty(current, active.spec, schema) : false}
      invalid={invalid}
      onSelect={(id) => {
        setActiveId(id)
        apply(views.find((v) => v.id === id))
      }}
      onSaveAs={async ({ name, isDefault }) => {
        const id = await actions.saveAs({ name, spec: toSpec(current, schema), isDefault })
        if (id) setActiveId(id)
        setInvalid(false)
      }}
      {...(active
        ? {
            onOverwrite: async () => {
              await actions.overwrite(active, toSpec(current, schema))
              setInvalid(false)
            },
          }
        : {})}
      onSetDefault={async (id, isDefault) => {
        const v = views.find((x) => x.id === id)
        if (v) await actions.setDefault(v, isDefault)
      }}
      onDelete={async (id) => {
        await actions.remove(id)
        if (id === activeId) {
          setActiveId(undefined)
          apply(undefined)
        }
      }}
      validate={(name, id) => validateSavedView({ ...(id ? { id } : {}), name, spec: toSpec(current, schema) }, views)}
    />
  )
}
