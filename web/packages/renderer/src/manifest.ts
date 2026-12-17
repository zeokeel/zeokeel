import type { CelUser } from '@zeokeel/cel'
import type { FormTypes, NavigationTypes, ViewTypes } from '@zeokeel/schema-types'
import type { GanttSpec } from './gantt.ts'
import type { PivotSpec } from './pivot.ts'
import type { ObjectSchema } from './schema.ts'
import type { TreeSpec } from './tree.ts'

/** 对象状态机中的一个流转（第 5.5.7 节，界面需要的部分）。 */
export interface TransitionInfo {
  name: string
  title?: string
  from: string[]
  to: string
  requiredFields?: string[]
  /** 流转参数的 JSON Schema。 */
  input?: ObjectSchema
}

export interface StateMachineInfo {
  field: string
  initial?: string
  transitions: TransitionInfo[]
}

export interface RelationInfo {
  object: string
  field: string
  title?: string
}

/**
 * 组成关系（主从单据，ADR-060，第 12.3.1 节）：明细随单据一起保存；表单中渲染为明细子表，详情中显示明细表格。
 */
export interface CompositionInfo {
  /** 关系名：create / update 入参与 get 的 expand 中明细数组的键。 */
  name: string
  /** 明细对象。 */
  object: string
  /** 明细上指向单据的关联字段（由服务端填写，界面不显示）。 */
  fk: string
  title?: string
  minItems: number
  maxItems: number
  /** 当前用户能否编辑明细（单据的 update 授权）。 */
  editable: boolean
  /** 明细可编辑条件（CEL，self 为单据）；编辑时按已保存的单据求值。 */
  editableWhen?: string
  orderBy?: string[]
}

/** 多语言显示名：BCP 47 语言标记 → 显示名（metadata.titles / x-zeokeel-titles，ADR-052）。 */
export type Titles = Readonly<Record<string, string>>

/** <app>.ui.manifest 中的一个对象。 */
export interface ManifestObject {
  /** 对象稳定 ID（obj_…）。 */
  id?: string
  title?: string
  titles?: Titles
  /** 记录显示名字段（第 5.5.9 节）；记录选择按它搜索。 */
  titleField?: string
  /** 对象的 JSON Schema，已按当前用户的字段权限标注 x-zeokeel-access。 */
  schema: ObjectSchema
  stateMachine?: StateMachineInfo
  relations?: Record<string, RelationInfo>
  /** 组成关系（旧后端省略）。 */
  compositions?: CompositionInfo[]
  /** 是否记录变更历史（history 能力存在）。 */
  history?: boolean
  /** 服务时限（ADR-091）：详情页据此调用 <app>.sla.get 显示时限区块；写回字段（状态字段带 x-zeokeel-ui.colors）。 */
  sla?: { name: string; title: string; dueField?: string; stateField?: string }[]
}

/** View / Form 资源：title 来自 metadata，spec 同 DSL。 */
export interface ViewDef {
  id?: string
  title?: string
  titles?: Titles
  spec: Omit<Partial<ViewTypes.ViewSpec>, 'type' | 'pivot' | 'gantt' | 'tree'> & {
    object: string
    /** pivot / gantt / tree 为 ADR-088 新增（schema-types 重新生成前在此补充）。 */
    type: ViewTypes.ViewSpec['type'] | 'pivot' | 'gantt' | 'tree'
    pivot?: PivotSpec
    gantt?: GanttSpec
    tree?: TreeSpec
  }
}
export interface FormDef {
  id?: string
  title?: string
  titles?: Titles
  spec: Partial<FormTypes.FormSpec> & { object: string }
}

/** 应用站点外观（DSL Application.spec.branding，已填入默认值，第 5.4 节）。 */
export interface SiteBranding {
  title: string
  logo?: string
  primaryColor: string
  navLayout: 'sidebar' | 'top'
  /** auto | todo | View 名 */
  home: string
  density: 'comfortable' | 'compact'
  footer?: string
}

/** manifest 的 app 字段（v2，第 10.4.2 节）：站点外壳据此显示标题、Logo、主色、环境与 "尚未发布" 状态。 */
export interface SiteAppInfo {
  key: string
  title: string
  titles?: Titles
  /** 应用默认语言（DSL 中 title 所用的语言，Application.spec.defaultLocale，ADR-052）。 */
  defaultLocale?: string
  description?: string
  icon?: string
  branding: SiteBranding
  env: 'prod' | 'test'
  launched: boolean
  /** 测试版中应用管理员的角色视角。 */
  actAs?: string
}

/** 当前用户可执行的一个动作（Action，第 5.9.1 节，ADR-050）。 */
export interface ActionInfo {
  id?: string
  title: string
  titles?: Titles
  description?: string
  /** 对象级动作的对象；省略为应用级动作。 */
  object?: string
  /** conversion 为单据转换（ADR-066）：按钮打开转换对话框，成功后打开生成的单据。 */
  kind: 'query' | 'mutation' | 'conversion'
  /** 参数的 JSON Schema；有属性时执行前弹出参数表单。 */
  input?: ObjectSchema
  /** 结果的 JSON Schema；有属性时在结果对话框中按字段显示名列出。 */
  output?: ObjectSchema
  risk: 'low' | 'medium' | 'high' | 'critical'
  confirm: 'none' | 'human' | 'approval'
  /** 执行前的确认文案。 */
  confirmText?: string
  /** 列表中可对选中的多条记录执行。 */
  bulk: boolean
  /** 单据转换的目标对象。 */
  to?: string
  /** 单据转换：源单据可转换的条件（CEL，self 为源单据）。 */
  when?: string
  /** when 引用了跨对象变量，界面不求值（以服务端结果为准）。 */
  whenServerOnly?: boolean
  /** 单据转换的明细：源组成关系与数量字段（部分转换）。 */
  lines?: { from: string; to: string; quantity?: string; converted?: string }
}

/**
 * <app>.ui.manifest 的输出（第 12.3.1 节；后端 internal/schema/uimanifest.Manifest）。
 */
/** 当前用户可用的打印模板（ADR-087）：对象可读且满足模板的角色限定。 */
export interface PrintTemplateDef {
  /** 模板稳定 ID（可省略）；调用 <obj>.print 用 printTemplates 的键（模板名）。 */
  id?: string
  title?: string
  titles?: Titles
  object: string
  /** record：每条记录一页起；list：多条记录排在一起（标签、清单）。 */
  mode?: 'record' | 'list' | string
  /** 纸张：A4、A5、60x40mm 等。 */
  paper?: string
  orientation?: 'portrait' | 'landscape' | string
}

export interface UiManifest {
  /** 由快照号、用户角色集合、部门与保存的视图计算；以 {ifNoneMatch} 再次调用时未变化只返回 {etag, notModified: true}。 */
  etag?: string
  /** 绑定的应用快照号。 */
  snapshot?: number
  /** 对象稳定 ID（obj_…）→ api_name（只含可读对象）；审批列表的 objectId 用它映射到记录链接。 */
  objectIds?: Record<string, string>
  /** 应用时区（CEL today() 等）；省略时使用浏览器时区。 */
  timeZone?: string
  /** 当前用户（CEL 的 user 变量，第 5.15.1 节）。 */
  user?: CelUser
  objects: Record<string, ManifestObject>
  navigation?: Partial<NavigationTypes.NavigationSpec>
  views?: Record<string, ViewDef>
  forms?: Record<string, FormDef>
  /** 当前用户可执行的动作，键为动作名（旧后端省略）。 */
  actions?: Record<string, ActionInfo>
  savedViews?: unknown[]
  /** v2 起由后端返回；旧后端省略。 */
  app?: SiteAppInfo
  /** 打印模板，键为模板名（ADR-087）；没有时省略。 */
  printTemplates?: Record<string, PrintTemplateDef>
}
