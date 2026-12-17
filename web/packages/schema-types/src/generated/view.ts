/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export type ViewColumn = (string | {
field: string
width?: number
})
export type GroupBy = (string | {
field: string
trunc?: ("day" | "week" | "month" | "quarter" | "year")
})

export interface ViewResource {
/**
 * <api-group>/v1alpha1 或 <api-group>/v1
 */
apiVersion: ("paas.example.com/v1alpha1" | "paas.example.com/v1")
kind: "View"
metadata: Metadata
spec: ViewSpec
}
export interface Metadata {
/**
 * api_name；同一应用、同一 kind 内唯一
 */
name: string
/**
 * 稳定 ID；新建时可省略，保存草稿时由平台生成，此后不可修改
 */
id?: string
/**
 * 默认语言的显示名
 */
title: string
titles?: Titles
/**
 * 说明；用于 MCP 工具描述
 */
description?: string
labels?: {
[k: string]: string | undefined
}
/**
 * <api-group>/ 前缀保留给平台
 */
annotations?: {
[k: string]: string | undefined
}
}
/**
 * 其他语言的显示名
 */
export interface Titles {
[k: string]: string | undefined
}
export interface ViewSpec {
object: string
type: ("table" | "kanban" | "calendar" | "dashboard" | "detail" | "pivot" | "gantt" | "tree")
table?: TableView
kanban?: KanbanView
calendar?: CalendarView
dashboard?: DashboardView
detail?: DetailView
pivot?: PivotView1
gantt?: GanttView
tree?: TreeView
filter?: FilterNode
/**
 * @maxItems 3
 */
sort?: []|[SortItem]|[SortItem, SortItem]|[SortItem, SortItem, SortItem]
/**
 * 视图上显示的流转和动作按钮
 */
actions?: string[]
}
export interface TableView {
columns?: ViewColumn[]
/**
 * 默认 50
 */
pageSize?: number
quickFilters?: string[]
}
export interface KanbanView {
/**
 * 必须是 enum 字段
 */
groupBy: string
card?: string[]
}
export interface CalendarView {
startField: string
endField?: string
titleField?: string
}
export interface DashboardView {
widgets: Widget[]
}
export interface Widget {
type: ("metric" | "bar" | "line" | "pie" | "table" | "pivot")
title: string
/**
 * 统计的对象，默认为视图的 object
 */
object?: string
/**
 * 同 aggregate 能力参数（第 7.4 节）
 */
aggregate?: {

}
pivot?: PivotView
/**
 * 多来源：别名 → {object, aggregate}，至多 4 个
 */
sources?: {
[k: string]: WidgetSource | undefined
}
/**
 * 多来源按此分组字段对齐
 */
join?: string
/**
 * @maxItems 8
 */
computed?: []|[WidgetComputed]|[WidgetComputed, WidgetComputed]|[WidgetComputed, WidgetComputed, WidgetComputed]|[WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed]|[WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed]|[WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed]|[WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed]|[WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed, WidgetComputed]
}
/**
 * type 为 pivot 时的交叉表配置
 */
export interface PivotView {
/**
 * @minItems 1
 * @maxItems 2
 */
rows: [GroupBy]|[GroupBy, GroupBy]
/**
 * @maxItems 1
 */
columns?: []|[GroupBy]
/**
 * @minItems 1
 * @maxItems 4
 */
metrics: [Metric]|[Metric, Metric]|[Metric, Metric, Metric]|[Metric, Metric, Metric, Metric]
totals?: PivotTotals
/**
 * 列分组最多显示的列数，默认 20
 */
maxColumns?: number
}
export interface Metric {
fn: ("count" | "count_distinct" | "sum" | "avg" | "min" | "max")
field?: string
as: string
}
export interface PivotTotals {
rows?: boolean
columns?: boolean
}
export interface WidgetSource {
object: string
/**
 * 同 aggregate 能力参数（第 7.4 节）
 */
aggregate: {

}
}
export interface WidgetComputed {
as: string
title: string
expr: string
format?: ("number" | "percent" | "money")
}
export interface DetailView {
sections: DetailSection[]
}
export interface DetailSection {
type: ("fields" | "related" | "history" | "files" | "approvals" | "comments")
title?: string
fields?: string[]
relation?: string
}
/**
 * 透视表（ADR-088）
 */
export interface PivotView1 {
/**
 * @minItems 1
 * @maxItems 2
 */
rows: [GroupBy]|[GroupBy, GroupBy]
/**
 * @maxItems 1
 */
columns?: []|[GroupBy]
/**
 * @minItems 1
 * @maxItems 4
 */
metrics: [Metric]|[Metric, Metric]|[Metric, Metric, Metric]|[Metric, Metric, Metric, Metric]
totals?: PivotTotals
/**
 * 列分组最多显示的列数，默认 20
 */
maxColumns?: number
}
/**
 * 甘特图（ADR-088）
 */
export interface GanttView {
startField: string
endField: string
titleField?: string
/**
 * percent（0–1）或 integer（0–100）
 */
progressField?: string
/**
 * 前置任务：本对象的 multiref 字段
 */
dependsOnField?: string
/**
 * 上级任务：本对象的 ref 字段
 */
parentField?: string
groupBy?: string
scale?: ("day" | "week" | "month")
}
/**
 * 树形列表（ADR-088）
 */
export interface TreeView {
/**
 * 本对象的 ref 字段（上级）
 */
parentField: string
titleField?: string
/**
 * @maxItems 8
 */
columns?: []|[string]|[string, string]|[string, string, string]|[string, string, string, string]|[string, string, string, string, string]|[string, string, string, string, string, string]|[string, string, string, string, string, string, string]|[string, string, string, string, string, string, string, string]
expandDepth?: number
orderBy?: string
}
/**
 * 结构同 query 能力的 filter（第 7.2.1 节）
 */
export interface FilterNode {
field?: string
op?: ("eq" | "ne" | "gt" | "gte" | "lt" | "lte" | "between" | "in" | "nin" | "contains" | "starts_with" | "is_null" | "has_any" | "has_all" | "subordinate_of" | "in_department" | "relative_date")
value?: unknown
and?: FilterNode1[]
or?: FilterNode1[]
not?: FilterNode1
}
export interface FilterNode1 {
field?: string
op?: ("eq" | "ne" | "gt" | "gte" | "lt" | "lte" | "between" | "in" | "nin" | "contains" | "starts_with" | "is_null" | "has_any" | "has_all" | "subordinate_of" | "in_department" | "relative_date")
value?: unknown
and?: FilterNode1[]
or?: FilterNode1[]
not?: FilterNode1
}
export interface SortItem {
field: string
dir?: ("asc" | "desc")
}
