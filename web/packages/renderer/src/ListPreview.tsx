import { useState } from 'react'
import type { PreviewList } from './preview.ts'
import type { ObjectSchema } from './schema.ts'
import { type SortItem, TableView } from './TableView.tsx'

export interface ListPreviewProps {
  schema: ObjectSchema
  list: PreviewList
}

/** 列表预览（第 14.6 节第 ③ 步）：真实的列表组件，列与快捷筛选来自草稿，示例行为空、不连数据。 */
export function ListPreview({ schema, list }: ListPreviewProps) {
  const [sort, setSort] = useState<SortItem[]>([])
  const [hidden, setHidden] = useState<string[]>([])
  const [quick, setQuick] = useState<Record<string, unknown>>({})
  return (
    <div data-testid="list-preview">
      <TableView
        schema={schema}
        columns={list.columns}
        widths={list.widths}
        rows={[]}
        sort={sort}
        onSortChange={setSort}
        hidden={hidden}
        onHiddenChange={setHidden}
        quickFilters={list.quickFilters}
        quick={quick}
        onQuickChange={setQuick}
      />
    </div>
  )
}
