// 预览 manifest（第 14.6 节第 ③ 步）：前端从 <app>.dsl.draft.get 的 content 生成与 <app>.ui.manifest 相同结构的 manifest，
// 按应用管理员视角（全部对象可读；字段除计算字段、自动编号与状态字段外可写），不经后端，不连数据。
// 规则与后端 internal/schema/uimanifest 一致（契约测试 preview.contract.test.ts 对同一 DSL 比较 objects / views / forms）。

import { asString, isRecord } from '@zeokeel/api-client'
import type {
  CompositionInfo,
  FormDef,
  ManifestObject,
  RelationInfo,
  SiteBranding,
  StateMachineInfo,
  UiManifest,
  ViewDef,
} from './manifest.ts'
import type { FieldMeta, FieldSchema, ObjectSchema } from './schema.ts'
import { viewColumns } from './viewmodel.ts'

type Json = Record<string, unknown>

/** 非空字符串；空串按缺失处理（预览 DSL 字段取值）。 */
const str = (v: unknown): string | undefined => {
  const s = asString(v)
  return s !== undefined && s !== '' ? s : undefined
}

interface Resource {
  kind: string
  name: string
  id?: string
  title?: string
  description?: string
  spec: Json
}

/** DSL content（{resources: [...]}，规范化 JSON）中的资源。 */
export function dslResources(content: unknown): Resource[] {
  const list = isRecord(content) && Array.isArray(content.resources) ? content.resources : []
  return list.filter(isRecord).flatMap((r): Resource[] => {
    const meta = isRecord(r.metadata) ? r.metadata : {}
    const kind = str(r.kind)
    const name = str(meta.name)
    if (!kind || !name) return []
    const out: Resource = { kind, name, spec: isRecord(r.spec) ? r.spec : {} }
    const id = str(meta.id)
    if (id) out.id = id
    const title = str(meta.title)
    if (title) out.title = title
    const description = str(meta.description)
    if (description) out.description = description
    return [out]
  })
}

/** 计算字段（公式、汇总、自动编号，后端 dsl.Schema.IsComputed）。 */
function computed(f: Json): boolean {
  return (
    !!str(f['x-zeokeel-formula']) ||
    f['x-zeokeel-rollup'] != null ||
    f['x-zeokeel-autonumber'] != null ||
    f['x-zeokeel-type'] === 'autonumber'
  )
}

/** 枚举值（enum 或 oneOf[].const；数组取 items），后端 dsl.Schema.EnumValues。 */
function enumValues(f: Json | undefined): string[] {
  if (!f) return []
  const src = f.type === 'array' && isRecord(f.items) ? f.items : f
  const out: string[] = []
  for (const e of Array.isArray(src.enum) ? src.enum : []) if (typeof e === 'string') out.push(e)
  for (const o of Array.isArray(src.oneOf) ? src.oneOf : [])
    if (isRecord(o) && typeof o.const === 'string') out.push(o.const)
  return out
}

function objectSchema(spec: Json): ObjectSchema {
  const s = isRecord(spec.schema) ? spec.schema : undefined
  if (!s) return { type: 'object', properties: {} }
  const smField = isRecord(spec.stateMachine) ? str(spec.stateMachine.field) : undefined
  const { properties, ...top } = s
  const props: Record<string, FieldSchema> = {}
  for (const [name, raw] of Object.entries(isRecord(properties) ? properties : {})) {
    const { 'x-zeokeel-db': _db, ...f } = isRecord(raw) ? raw : {}
    const access = computed(f) || name === smField ? 'read' : 'write'
    props[name] = { ...f, 'x-zeokeel-access': access } as FieldSchema
  }
  return { ...top, properties: props } as ObjectSchema
}

function stateMachine(spec: Json, schema: Json | undefined): StateMachineInfo | undefined {
  const sm = spec.stateMachine
  if (!isRecord(sm)) return undefined
  const field = str(sm.field) ?? ''
  const props = schema && isRecord(schema.properties) ? schema.properties : {}
  const states = enumValues(isRecord(props[field]) ? (props[field] as Json) : undefined)
  const out: StateMachineInfo = { field, transitions: [] }
  const initial = str(sm.initial)
  if (initial) out.initial = initial
  for (const t of Array.isArray(sm.transitions) ? sm.transitions : []) {
    if (!isRecord(t)) continue
    const to = str(t.to) ?? ''
    const from = (Array.isArray(t.from) ? t.from : []).filter((x): x is string => typeof x === 'string')
    const tr: StateMachineInfo['transitions'][number] = {
      name: str(t.name) ?? '',
      from: from.includes('*') ? states.filter((s) => s !== to) : from,
      to,
    }
    const title = str(t.title)
    if (title) tr.title = title
    if (Array.isArray(t.requiredFields) && t.requiredFields.length > 0) tr.requiredFields = t.requiredFields as string[]
    if (isRecord(t.input)) tr.input = t.input as ObjectSchema
    out.transitions.push(tr)
  }
  return out
}

/** Application.spec.branding 填入默认值（后端 dsl.Application.ResolveBranding）。 */
export function resolveBranding(app: Pick<Resource, 'name' | 'title' | 'spec'> | undefined, key: string): SiteBranding {
  const b = app && isRecord(app.spec.branding) ? app.spec.branding : {}
  const out: SiteBranding = {
    title: str(b.title) ?? app?.title ?? app?.name ?? key,
    primaryColor: str(b.primaryColor) ?? '#3358D4',
    navLayout: b.navLayout === 'top' ? 'top' : 'sidebar',
    home: str(b.home) ?? 'auto',
    density: b.density === 'compact' ? 'compact' : 'comfortable',
  }
  const logo = str(b.logo)
  if (logo) out.logo = logo
  const footer = str(b.footer)
  if (footer) out.footer = footer
  return out
}

type NavItem = Json & { children?: NavItem[] }

function navItems(items: unknown, object: (n: string) => boolean, view: (n: string) => boolean): NavItem[] {
  const out: NavItem[] = []
  for (const raw of Array.isArray(items) ? items : []) {
    if (!isRecord(raw)) continue
    const it: NavItem = { ...raw }
    if (str(it.view)) {
      if (!view(it.view as string)) continue
    } else if (str(it.object)) {
      if (!object(it.object as string)) continue
    } else if (str(it.builtin)) {
      // 内置项（我的待办等）照常显示
    } else if (Array.isArray(it.children) && it.children.length > 0) {
      it.children = navItems(it.children, object, view)
      if (it.children.length === 0) continue
    }
    out.push(it)
  }
  return out
}

/**
 * 由 DSL content 生成预览 manifest（应用管理员视角）。etag / snapshot / savedViews 为占位；
 * user 为预览用户（角色 admin）；app.launched 为 false（预览的是草稿）。
 */
export function manifestFromDsl(key: string, content: unknown): UiManifest {
  const rs = dslResources(content)
  const app = rs.find((r) => r.kind === 'Application')
  const objects = rs.filter((r) => r.kind === 'Object')
  const exists = new Set(objects.map((o) => o.name))
  const has = (n: string) => exists.has(n)
  const historyDefault = !(app && isRecord(app.spec.recordHistory) && app.spec.recordHistory.enabled === false)

  const m: UiManifest = {
    etag: '"preview"',
    snapshot: 0,
    user: { id: '', roles: ['admin'], departments: [] },
    objects: {},
    objectIds: {},
    views: {},
    forms: {},
    savedViews: [],
  }
  const tz = app ? str(app.spec.timezone) : undefined
  if (tz) m.timeZone = tz

  for (const o of objects) {
    const schema = isRecord(o.spec.schema) ? o.spec.schema : undefined
    const obj: ManifestObject = { schema: objectSchema(o.spec), history: historyDefault }
    if (o.id) obj.id = o.id
    if (o.title) obj.title = o.title
    const tf = str(o.spec.titleField)
    if (tf) obj.titleField = tf
    if (typeof o.spec.history === 'boolean') obj.history = o.spec.history
    const disabled =
      isRecord(o.spec.capabilities) && Array.isArray(o.spec.capabilities.disabled) ? o.spec.capabilities.disabled : []
    if (disabled.includes('history')) obj.history = false
    const sm = stateMachine(o.spec, schema)
    if (sm) obj.stateMachine = sm
    if (isRecord(o.spec.relations)) {
      for (const [name, r] of Object.entries(o.spec.relations)) {
        if (!isRecord(r) || !has(String(r.object))) continue
        const rel: RelationInfo = { object: String(r.object), field: String(r.field ?? '') }
        const title = str(r.title)
        if (title) rel.title = title
        obj.relations = { ...obj.relations, [name]: rel }
        // 组成关系（ADR-060）：预览按 admin 视角，明细可编辑
        if (r.composition === true) {
          const c: CompositionInfo = {
            name,
            object: rel.object,
            fk: rel.field,
            minItems: typeof r.minItems === 'number' ? r.minItems : 0,
            maxItems: typeof r.maxItems === 'number' ? r.maxItems : 200,
            editable: true,
          }
          if (title) c.title = title
          const when = str(r.editableWhen)
          if (when) c.editableWhen = when
          if (Array.isArray(r.orderBy)) c.orderBy = r.orderBy.map(String)
          obj.compositions = [...(obj.compositions ?? []), c].sort((a, b) => a.name.localeCompare(b.name))
        }
      }
    }
    m.objects[o.name] = obj
    if (o.id && m.objectIds) m.objectIds[o.id] = o.name
  }

  const viewOK = new Set<string>()
  for (const v of rs.filter((r) => r.kind === 'View')) {
    if (!has(String(v.spec.object))) continue
    viewOK.add(v.name)
    const d = { spec: v.spec } as ViewDef
    if (v.id) d.id = v.id
    if (v.title) d.title = v.title
    ;(m.views as Record<string, ViewDef>)[v.name] = orderDef(d)
  }
  for (const f of rs.filter((r) => r.kind === 'Form')) {
    if (!has(String(f.spec.object))) continue
    const d = { spec: f.spec } as FormDef
    if (f.id) d.id = f.id
    if (f.title) d.title = f.title
    ;(m.forms as Record<string, FormDef>)[f.name] = orderDef(d)
  }
  const nav = rs.find((r) => r.kind === 'Navigation')
  if (nav) m.navigation = { items: navItems(nav.spec.items, has, (n) => viewOK.has(n)) } as UiManifest['navigation']

  m.app = {
    key,
    title: app?.title ?? key,
    branding: resolveBranding(app, key),
    env: 'test',
    launched: false,
  }
  const desc = app?.description
  if (desc) m.app.description = desc
  const icon = app ? str(app.spec.icon) : undefined
  if (icon) m.app.icon = icon
  return m
}

/** {id, title, spec} 的键顺序与后端一致（便于查看）。 */
function orderDef<T extends { id?: string; title?: string; spec: unknown }>(d: T): T {
  const { id, title, spec } = d
  return { ...(id ? { id } : {}), ...(title ? { title } : {}), spec } as T
}

/** 列表预览的一项（第 14.6 节第 ③ 步）。 */
export interface PreviewList {
  object: string
  /** 所用的 table 视图；没有时为自动生成的列表。 */
  view?: string
  title: string
  columns: FieldMeta[]
  widths: Record<string, number>
  quickFilters: string[]
}

/** 每个对象的列表预览：取该对象的第一个 table 视图（列、快捷筛选），没有时按字段自动生成。 */
export function previewLists(m: UiManifest): PreviewList[] {
  return Object.entries(m.objects).map(([object, o]) => {
    const v = Object.entries(m.views ?? {}).find(([, d]) => d.spec.object === object && d.spec.type === 'table')
    const { columns, widths } = viewColumns(o.schema, v?.[1].spec.table)
    const out: PreviewList = {
      object,
      title: v?.[1].title ?? o.title ?? object,
      columns,
      widths,
      quickFilters: (v?.[1].spec.table?.quickFilters ?? []).filter(
        (f) => columns.some((c) => c.name === f) || f in (o.schema.properties ?? {}),
      ),
    }
    if (v) out.view = v[0]
    return out
  })
}
