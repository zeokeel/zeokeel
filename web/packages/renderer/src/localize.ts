// DSL 显示名的多语言（规格第 5.3.1 节、第 12.7 节，ADR-052）：metadata.titles / 字段的 x-zeokeel-titles，
// 按用户界面语言选取，缺省回落 title。manifest 读取后统一换成当前语言（桌面端与移动端共用）。
import type { ActionInfo, ManifestObject, Titles, UiManifest } from './manifest.ts'
import type { FieldSchema, ObjectSchema } from './schema.ts'

const lang = (tag: string) => tag.toLowerCase().split('-')[0] ?? ''

/**
 * pickTitle：先取与 locale 完全相同（不区分大小写）的标记；否则 locale 与应用默认语言（title 所用的语言，
 * Application.spec.defaultLocale）主语言相同时用 title；再取主语言相同的第一项（按键排序）；都没有时为 title。
 */
export function pickTitle(
  title: string | undefined,
  titles: Titles | undefined,
  locale: string,
  defaultLocale = 'zh-CN',
): string | undefined {
  if (!titles) return title
  const want = locale.toLowerCase()
  const keys = Object.keys(titles)
    .filter((k) => titles[k])
    .sort()
  const exact = keys.find((k) => k.toLowerCase() === want)
  if (exact !== undefined) return titles[exact]
  if (lang(want) === lang(defaultLocale)) return title
  const k = keys.find((x) => lang(x) === lang(want))
  return k !== undefined ? titles[k] : title
}

/** 一次本地化：记录是否有任何显示名改变（没有时返回原对象，保持引用稳定）。 */
class Localizer {
  changed = false
  constructor(
    private readonly locale: string,
    private readonly defaultLocale: string | undefined,
  ) {}

  title(title: string | undefined, titles: Titles | undefined): string | undefined {
    const t = pickTitle(title, titles, this.locale, this.defaultLocale)
    if (t !== title) this.changed = true
    return t
  }

  field(s: FieldSchema): FieldSchema {
    const titles = s['x-zeokeel-titles'] as Titles | undefined
    if (!titles) return s
    const t = this.title(s.title, titles)
    return t === s.title ? s : { ...s, ...(t !== undefined ? { title: t } : {}) }
  }

  schema<S extends ObjectSchema | undefined>(s: S): S {
    if (!s?.properties) return s
    const props: Record<string, FieldSchema> = {}
    let any = false
    for (const [k, v] of Object.entries(s.properties)) {
      props[k] = this.field(v)
      any ||= props[k] !== v
    }
    return any ? { ...s, properties: props } : s
  }

  object(o: ManifestObject): ManifestObject {
    const out: ManifestObject = { ...o, schema: this.schema(o.schema) }
    const t = this.title(o.title, o.titles)
    if (t !== undefined) out.title = t
    if (o.stateMachine) {
      out.stateMachine = {
        ...o.stateMachine,
        transitions: o.stateMachine.transitions.map((tr) => (tr.input ? { ...tr, input: this.schema(tr.input) } : tr)),
      }
    }
    return out
  }

  action(a: ActionInfo): ActionInfo {
    const out: ActionInfo = { ...a, title: this.title(a.title, a.titles) ?? a.title }
    if (a.input) out.input = this.schema(a.input)
    if (a.output) out.output = this.schema(a.output)
    return out
  }
}

function mapValues<T>(rec: Record<string, T> | undefined, fn: (v: T) => T): Record<string, T> | undefined {
  if (!rec) return rec
  return Object.fromEntries(Object.entries(rec).map(([k, v]) => [k, fn(v)]))
}

/** localizeManifest：把应用、对象、字段（含流转与动作参数）、视图、表单、动作的 title 换成 locale 的显示名。不修改输入。 */
export function localizeManifest(m: UiManifest, locale: string): UiManifest {
  const l = new Localizer(locale, m.app?.defaultLocale)
  const titled = <T extends { title?: string; titles?: Titles }>(v: T): T => {
    const t = l.title(v.title, v.titles)
    return t === v.title ? v : { ...v, title: t }
  }
  const out: UiManifest = {
    ...m,
    objects: mapValues(m.objects, (o) => l.object(o)) ?? {},
  }
  if (m.views) out.views = mapValues(m.views, titled)
  if (m.forms) out.forms = mapValues(m.forms, titled)
  if (m.printTemplates) out.printTemplates = mapValues(m.printTemplates, titled)
  if (m.actions) out.actions = mapValues(m.actions, (a) => l.action(a))
  if (m.app) {
    const title = l.title(m.app.title, m.app.titles) ?? m.app.title
    // branding.title 缺省等于应用显示名（第 5.4 节）：此时随之换成当前语言
    const branding = m.app.branding.title === m.app.title ? { ...m.app.branding, title } : m.app.branding
    out.app = { ...m.app, title, branding }
  }
  return l.changed ? out : m
}
