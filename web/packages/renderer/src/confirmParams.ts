// 确认卡参数的业务化显示（第 12.4 节、ADR-217、ADR-263）：控制台 /confirm/:id、对话内确认卡与移动端确认页共用。
// 标题：输入 Schema 的 title（后端从能力目录给出）优先，其次应用清单中对象字段的标题，再次常见参数名的中文名；
// 值：有字段元数据时按字段类型格式化（选项标签、金额、日期、人员姓名、关联记录标题、是 / 否）；
// 没有时（平台能力、<app>.role.* 等非对象能力）按常见参数名显示人员姓名、部门 / 应用 / 角色名称、主体类型与是 / 否。
import { type ConfirmationParam, isUuid } from '@zeokeel/api-client'
import { type FormatOptions, formatValue } from './format.ts'
import type { FieldMeta } from './schema.ts'

export interface ParamRow {
  name: string
  title: string
  text: string
  /** 查不到名称的系统编号（UUID）：确认卡放进 "技术详情"，不在参数表里显示（N1，ADR-373）。 */
  internal?: true
}

export interface ParamLookups {
  /** 用户 ID → 姓名（未知时返回 ID 或简写）。 */
  userName?: (id: string) => string
  /** 关联记录的标题（字段名 + 记录 ID）；未取到时 undefined。 */
  refTitle?: (field: string, id: string) => string | undefined
  /** 能力 ID：区分平台角色与应用角色。 */
  capabilityId?: string
  /** 文案查找（i18n 键 → 文案，键不存在时 undefined）：常见参数的中文标题与枚举；params 用于插值。 */
  label?: (key: string, params?: Record<string, unknown>) => string | undefined
  /** 部门 ID → 名称。 */
  deptName?: (id: string) => string | undefined
  /** 用户组 ID → 名称。 */
  groupName?: (id: string) => string | undefined
  /** 应用 key → 显示名。 */
  appName?: (key: string) => string | undefined
  /** 应用角色程序名 / ID → 显示名。 */
  roleTitle?: (role: string) => string | undefined
  /** 技能步骤确认（platform.skill.step.confirm）：技能标识与第几步 → 技能名称与步骤标题（N1，ADR-373）。 */
  skillStep?: (skill: string, step: number | undefined) => { skillTitle?: string; stepTitle?: string } | undefined
}

/** 技能中 "需人工确认" 的步骤（ADR-337）。 */
export const SKILL_STEP_CONFIRM = 'platform.skill.step.confirm'

/** 平台设置写入：values 是 { 设置键: 新值 }（批量）或 key + value（单项）；确认卡展开成业务名称行，不显示原始 JSON。 */
const SETTINGS_UPDATE = 'platform.settings.update'

/** 设置项的业务名称：confirmParam.setting.<键的点换下划线>；查不到时退回 "设置值"（不露出内部键名）。 */
function settingTitle(key: string, look: ParamLookups): string {
  return (
    look.label?.(`confirmParam.setting.${key.replaceAll('.', '_')}`) ?? look.label?.('confirmParam.title.value') ?? key
  )
}

const settingText = (v: unknown, fmt: FormatOptions): string =>
  typeof v === 'boolean' ? (v ? fmt.yes : fmt.no) : plain(v)

/** 参数与预览一律按纯文本显示（第 12.4 节：不渲染调用方提供的任何文字）。 */
export function plain(v: unknown): string {
  if (v === null || v === undefined) return ''
  return typeof v === 'string' ? v : JSON.stringify(v)
}

const ids = (v: unknown): string[] => (Array.isArray(v) ? v : [v]).filter((x): x is string => typeof x === 'string')

function text(f: FieldMeta | undefined, v: unknown, fmt: FormatOptions, look: ParamLookups): string {
  if (!f) return plain(v)
  switch (f.type) {
    case 'user':
    case 'multiuser':
      if (look.userName && ids(v).length > 0) return ids(v).map(look.userName).join('、')
      break
    case 'ref':
    case 'multiref':
      if (ids(v).length > 0)
        return ids(v)
          .map((id) => look.refTitle?.(f.name, id) ?? id)
          .join('、')
      break
  }
  return formatValue(f, v, fmt)
}

const USER_PARAMS = new Set(['userId', 'userIds', 'ownerId', 'assigneeId'])
const DEPT_PARAMS = new Set(['departmentId', 'scopeDepartmentId'])

/** 用查找函数把一个或多个 ID 换成名称；查不到的保留原值。 */
function names(v: unknown, find: ((id: string) => string | undefined) | undefined): string | undefined {
  const list = ids(v)
  if (!find || list.length === 0) return undefined
  return list.map((id) => find(id) ?? id).join('、')
}

/** 常见参数名的值（没有对象字段元数据时）；识别不了返回 undefined。 */
function wellKnownText(
  p: ConfirmationParam,
  all: readonly ConfirmationParam[],
  fmt: FormatOptions,
  look: ParamLookups,
): string | undefined {
  const v = p.value
  if (typeof v === 'boolean') return v ? fmt.yes : fmt.no
  if (USER_PARAMS.has(p.name)) return names(v, look.userName)
  if (DEPT_PARAMS.has(p.name)) return names(v, look.deptName)
  switch (p.name) {
    case 'groupId':
      return names(v, look.groupName)
    case 'app':
    case 'appKey':
      return names(v, look.appName)
    case 'subjectType':
      return typeof v === 'string' ? look.label?.(`confirmParam.subjectType.${v}`) : undefined
    case 'subjectId': {
      const kind = all.find((x) => x.name === 'subjectType')?.value
      if (kind === 'user') return names(v, look.userName)
      if (kind === 'department') return names(v, look.deptName)
      if (kind === 'group') return names(v, look.groupName)
      return undefined
    }
    case 'role':
    case 'roleId':
      if (typeof v !== 'string') return undefined
      return look.capabilityId?.startsWith('platform.')
        ? look.label?.(`confirmParam.platformRole.${v}`)
        : look.roleTitle?.(v)
  }
  return undefined
}

const SECRET_PARAMS = /^(password|secret|secrets|apiKey|clientSecret|token)$/i

/** 能力所属的对象（platform.<对象…>.<操作>）：id / key 参数按它命名，如 platform.user.session.revoke → user_session。 */
function resourceKeys(capabilityId: string | undefined): string[] {
  const segs = (capabilityId ?? '').split('.')
  if (segs[0] !== 'platform' || segs.length < 3) return []
  const path = segs.slice(1, -1)
  const out: string[] = []
  for (let n = path.length; n >= 1; n--) out.push(`confirmParam.resource.${path.slice(0, n).join('_')}`)
  return out
}

/** 输入 Schema 的说明截到第一个标点：足够短且不是英文标识时可作标题（新能力没有中文标题时的兜底）。 */
function shortDescription(d: string | undefined): string | undefined {
  const head = (d ?? '').split(/[（(：:，,。;；\n]/)[0]?.trim() ?? ''
  return head !== '' && head.length <= 12 && !/^[\x20-\x7e]+$/.test(head) ? head : undefined
}

function first(look: ParamLookups, keys: readonly string[]): string | undefined {
  for (const k of keys) {
    const v = look.label?.(k)
    if (v !== undefined) return v
  }
  return undefined
}

/** 参数标题：输入 Schema 标题 → 对象字段标题 → 本能力专用 → id / key 按对象命名 → 常见参数名 → Schema 说明 → 键名。 */
function titleOf(p: ConfirmationParam, f: FieldMeta | undefined, look: ParamLookups): string {
  if (p.title && p.title !== p.name) return p.title
  if (f?.title) return f.title
  const cap = look.capabilityId?.replace(/\./g, '_')
  return (
    first(look, [
      ...(cap ? [`confirmParam.cap.${cap}.${p.name}`] : []),
      ...(p.name === 'id' || p.name === 'key' ? resourceKeys(look.capabilityId) : []),
      `confirmParam.title.${p.name}`,
    ]) ??
    shortDescription(p.description) ??
    p.name
  )
}

const stepNo = (v: unknown): number | undefined => (typeof v === 'number' && Number.isFinite(v) ? v : undefined)

/** 技能步骤确认的技能名称与步骤；查不到名称时用 "你的个人技能"，不露出内部标识。 */
function skillStepNames(
  params: readonly ConfirmationParam[],
  look: ParamLookups,
): { skill: string; step?: number; stepText?: string } {
  const raw = params.find((x) => x.name === 'skill')?.value
  const step = stepNo(params.find((x) => x.name === 'step')?.value)
  const info = typeof raw === 'string' ? look.skillStep?.(raw, step) : undefined
  const skill =
    info?.skillTitle ??
    (typeof raw === 'string' && raw !== '' && !raw.startsWith('personal-') && !isUuid(raw)
      ? raw
      : (look.label?.('confirmParam.skillStep.unnamed') ?? ''))
  if (step === undefined) return { skill }
  const stepText = info?.stepTitle
    ? look.label?.('confirmParam.skillStep.stepTitled', { n: step, title: info.stepTitle })
    : look.label?.('confirmParam.skillStep.step', { n: step })
  return { skill, step, ...(stepText ? { stepText } : {}) }
}

/**
 * 确认卡的一句话说明（对话内确认卡的提示行、确认页没有预览时的摘要）；没有专门说明的能力返回 undefined。
 * 目前：技能步骤确认 "技能「xx」执行到第 N 步，需要你确认后继续。"（N1，ADR-373）。
 */
export function confirmIntro(params: readonly ConfirmationParam[], look: ParamLookups): string | undefined {
  if (look.capabilityId !== SKILL_STEP_CONFIRM) return undefined
  const n = skillStepNames(params, look)
  if (n.step === undefined) return undefined
  return look.label?.('confirmParam.skillStep.intro', { skill: n.skill, step: n.step })
}

/** 值仍是查不到名称的系统编号（UUID）。 */
function isBareId(v: unknown, shown: string): boolean {
  const list = Array.isArray(v) ? v : [v]
  return list.length > 0 && list.every(isUuid) && shown === list.join('、')
}

/** 参数 → 显示行。fields：对象字段（应用清单）或输入 Schema 生成的字段元数据。 */
export function paramRows(
  params: readonly ConfirmationParam[],
  fields: readonly FieldMeta[],
  fmt: FormatOptions,
  look: ParamLookups = {},
): ParamRow[] {
  const byName = new Map(fields.map((f) => [f.name, f]))
  const skill = look.capabilityId === SKILL_STEP_CONFIRM ? skillStepNames(params, look) : undefined
  const rowOf = (p: ConfirmationParam): ParamRow => {
    const f = byName.get(p.name)
    const title = titleOf(p, f, look)
    let value = f ? text(f, p.value, fmt, look) : (wellKnownText(p, params, fmt, look) ?? plain(p.value))
    if (skill && p.name === 'skill') value = skill.skill
    if (skill && p.name === 'step' && skill.stepText) value = skill.stepText
    if (!f && SECRET_PARAMS.test(p.name) && p.value !== '' && p.value !== null && p.value !== undefined)
      value = look.label?.('confirmParam.masked') ?? value
    const row: ParamRow = { name: p.name, title, text: value }
    if (isBareId(p.value, value)) row.internal = true
    return row
  }
  if (look.capabilityId === SETTINGS_UPDATE) {
    const values = params.find((x) => x.name === 'values')
    const k = params.find((x) => x.name === 'key')
    const v = params.find((x) => x.name === 'value')
    const rest = params.filter((x) => !['values', 'key', 'value'].includes(x.name))
    if (values?.value && typeof values.value === 'object' && !Array.isArray(values.value)) {
      const rows = Object.entries(values.value as Record<string, unknown>).map(([key, val]) => ({
        name: key,
        title: settingTitle(key, look),
        text: settingText(val, fmt),
      }))
      return [...rows, ...rest.map(rowOf)]
    }
    if (k && typeof k.value === 'string') {
      return [
        { name: k.value, title: settingTitle(k.value, look), text: v ? settingText(v.value, fmt) : '' },
        ...rest.map(rowOf),
      ]
    }
  }
  return params.map(rowOf)
}

/** `<app>.<对象>.<操作>[.…]` 的应用与对象；平台能力（platform.*）与两段式能力没有对象。 */
export function objectOfCapability(capabilityId: string): { app: string; object: string } | undefined {
  const [app, object, op] = capabilityId.split('.')
  if (!app || !object || !op || app === 'platform') return undefined
  return { app, object }
}

/** `<app>.role.<操作>`（应用角色能力）的应用 key。 */
export function roleCapabilityApp(capabilityId: string): string | undefined {
  const [app, kind, op] = capabilityId.split('.')
  return app && app !== 'platform' && kind === 'role' && op ? app : undefined
}
