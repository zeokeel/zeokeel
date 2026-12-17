// 仪表盘与保存的视图使用的能力的输入 / 输出类型（规格第 7.4 节、第 12.9 节）。
// <obj>.aggregate 的输出与后端 internal/data/query.AggResult 一致；<app>.view.* 与 manifest.savedViews 的结构见第 12.9 节。

export type AggregateTrunc = 'day' | 'week' | 'month' | 'quarter' | 'year'

/** 分组项：字段名，或日期字段的截断（第 7.4 节）。 */
export type AggregateGroupBy = string | { field: string; trunc?: AggregateTrunc }

export type AggregateFn = 'count' | 'count_distinct' | 'sum' | 'avg' | 'min' | 'max'

export interface AggregateMetric {
  fn: AggregateFn
  field?: string
  as: string
}

/** <obj>.aggregate 的输入（第 7.4 节）。 */
export interface AggregateInput {
  filter?: unknown
  groupBy?: AggregateGroupBy[]
  metrics: AggregateMetric[]
  having?: unknown
  sort?: { field: string; dir?: 'asc' | 'desc' }[]
  limit?: number
}

/**
 * <obj>.aggregate 的输出：每行以 groupBy 字段名和 metrics 的 as 为键；
 * decimal 为字符串；ref 分组值为 {id, title}（目标记录不可读时 title 为 null）。
 */
export interface AggregateOutput {
  items: Record<string, unknown>[]
}

/** 保存的视图的内容（第 12.9 节）：字段用稳定 ID（fld_…）引用，系统列保留原名。 */
export interface SavedViewSpec {
  /** 结构同第 7.2.1 节。 */
  filter?: unknown
  sort?: { field: string; desc: boolean }[]
  columns?: { field: string; width?: number }[]
  /** ≤ 200 */
  pageSize?: number
}

/** 随 <app>.ui.manifest 返回的当前用户的一个保存的视图（第 12.9 节）。 */
export interface SavedView {
  id: string
  /** 对象 api_name */
  object: string
  /** 所基于的 View 的 api_name；空表示对象默认列表。 */
  baseView?: string | null
  name: string
  spec: SavedViewSpec
  isDefault: boolean
  updatedAt?: string
}

/** <app>.view.save 的输入（第 12.9 节）：省略 id 为新建，否则覆盖。 */
export interface SavedViewSaveInput {
  id?: string
  object: string
  baseView?: string
  name: string
  spec: SavedViewSpec
  isDefault?: boolean
}

/** <app>.view.save 的输出（第 12.9 节）。 */
export interface SavedViewSaveOutput {
  id: string
}
