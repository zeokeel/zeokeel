// 站点设置的定义与值的编辑（platform.settings.get / update；类型与后端 validateSetting 一致，规格第 15.1.2 节）。

export type SettingType =
  | 'string'
  | 'number'
  | 'integer'
  | 'boolean'
  | 'json'
  /** Go 时长字符串，例如 8h、30m。 */
  | 'duration'
  /** 字符串数组，逐项输入。 */
  | 'stringList'
  /** security.password_policy：只编辑 minLength（≥ 10）。 */
  | 'passwordPolicy'
  /** 词表（企业分词词典 search.custom_words）：多行文本，每行一个词。 */
  | 'wordList'
  /** 按角色的导出上限（quota.export_rows_per_day.roles）：{应用: {角色: 行数}}，逐行编辑（应用、角色、行数）。 */
  | 'roleQuota'
  /** 网络日志保留天数（ADR-525）：0 表示永久保留，其余不少于 180 天（《网络安全法》要求留存不少于六个月）。 */
  | 'logRetentionDays'
  /** 运行记录保留天数（ADR-527）：0 表示永久保留，其余不少于 30 天。 */
  | 'recordRetentionDays'

interface SettingDef {
  key: string
  type: SettingType
}

/** 规格第 15.1.2 节中可在运行时调整、由本页编辑的设置（按显示顺序）。 */
const EDITABLE: readonly SettingDef[] = [
  { key: 'site.name', type: 'string' },
  { key: 'security.session_idle_timeout', type: 'duration' },
  { key: 'security.session_absolute_timeout', type: 'duration' },
  { key: 'security.password_policy', type: 'passwordPolicy' },
  { key: 'ratelimit.read_rps', type: 'number' },
  { key: 'ratelimit.write_rps', type: 'number' },
  { key: 'quota.export_rows_per_day', type: 'integer' },
  { key: 'quota.export_rows_per_day.roles', type: 'roleQuota' },
  { key: 'quota.bulk_max', type: 'integer' },
  { key: 'audit.retention_days', type: 'logRetentionDays' },
  { key: 'call_log.retention_days', type: 'logRetentionDays' },
  { key: 'agent.activity_retention_days', type: 'logRetentionDays' },
  { key: 'retention.records_days', type: 'recordRetentionDays' },
  { key: 'app.max_unlaunched_per_user', type: 'integer' },
  { key: 'files.mime_allowlist', type: 'stringList' },
  { key: 'oauth.cimd_allowed_domains', type: 'stringList' },
  { key: 'search.custom_words', type: 'wordList' },
]

const DEF = new Map(EDITABLE.map((d) => [d.key, d]))

/** 初始化或运维命令写入的系统设置：只读，后端拒绝修改（platform/settings.go readOnlySettings）。 */
export const READ_ONLY_SETTINGS = ['deployment_id', 'dsl.api_group', 'pg.last_major_version'] as const

export interface SettingRow {
  key: string
  /** 未设置时为 undefined（使用配置文件或内置默认值）。 */
  value: unknown
  type: SettingType
  set: boolean
}

/** i18n 键：设置键中的点换成下划线（i18next 以点分隔键路径）。 */
export function settingLabelKey(key: string): string {
  return `admin.setting.known.${key.replaceAll('.', '_')}`
}

/** 编辑对话框中输入框的标签：词表为 "词语（每行一个）"，按角色的导出上限为 "各角色的每日导出上限"，其他为 "值"。 */
export function settingValueLabelKey(type: SettingType): string {
  if (type === 'wordList') return 'admin.setting.words'
  if (type === 'roleQuota') return 'admin.setting.roleQuotaValue'
  return 'admin.setting.value'
}

/** 未设置时显示的默认值说明（admin.setting.default.<键>）。 */
export function settingDefaultKey(key: string): string {
  return `admin.setting.default.${key.replaceAll('.', '_')}`
}

/** 按角色导出上限的一行。 */
export interface RoleQuotaRow {
  app: string
  role: string
  rows: number | undefined
}

/** {应用: {角色: 行数}} → 行列表（编辑用）。 */
export function roleQuotaRows(v: unknown): RoleQuotaRow[] {
  if (!v || typeof v !== 'object' || Array.isArray(v)) return []
  const out: RoleQuotaRow[] = []
  for (const [app, roles] of Object.entries(v as Record<string, unknown>)) {
    if (!roles || typeof roles !== 'object') continue
    for (const [role, n] of Object.entries(roles as Record<string, unknown>)) {
      out.push({ app, role, rows: typeof n === 'number' ? n : undefined })
    }
  }
  return out
}

export function settingHintKey(key: string): string {
  return `admin.setting.hint.${key.replaceAll('.', '_')}`
}

export function settingType(key: string): SettingType {
  return DEF.get(key)?.type ?? 'json'
}

export const isReadOnlySetting = (key: string) => (READ_ONLY_SETTINGS as readonly string[]).includes(key)

/** assistant.* 由 "AI 模型" 页（/admin/ai）管理，通用列表不再展示。 */
const isAssistant = (key: string) => key.startsWith('assistant.')

/** 设置中是否有 assistant.* 键（系统设置页据此提示前往 "AI 模型" 页）。 */
export function hasAssistantSettings(settings: Record<string, unknown>): boolean {
  return Object.keys(settings).some(isAssistant)
}

/**
 * 可编辑的设置：只列出规格定义的设置（未设置的也列出，显示默认值说明）。
 * 只读的系统设置、通知渠道（专门编辑区）、MCP 客户端策略（OAuth 客户端页）、assistant.*（AI 模型页）与未定义的键不在其中。
 */
export function settingRows(settings: Record<string, unknown>): SettingRow[] {
  return EDITABLE.map(({ key, type }) => ({
    key,
    type,
    value: settings[key],
    set: Object.hasOwn(settings, key),
  }))
}

/** 只读的系统设置（存在的项）。 */
export function systemSettingRows(settings: Record<string, unknown>): Array<{ key: string; value: unknown }> {
  return READ_ONLY_SETTINGS.filter((k) => Object.hasOwn(settings, k)).map((key) => ({ key, value: settings[key] }))
}

export function formatSettingValue(v: unknown, type: SettingType): string {
  if (v === undefined) return ''
  switch (type) {
    case 'string':
    case 'duration':
      return typeof v === 'string' ? v : JSON.stringify(v)
    case 'stringList':
      return Array.isArray(v) ? v.join('、') : JSON.stringify(v)
    case 'wordList': {
      if (!Array.isArray(v)) return JSON.stringify(v)
      const head = v.slice(0, WORD_PREVIEW).join('、')
      return v.length > WORD_PREVIEW ? `${head} … (${v.length})` : head
    }
    case 'roleQuota':
      return roleQuotaRows(v)
        .map((r) => `${r.app} · ${r.role}：${r.rows ?? ''}`)
        .join('；')
    case 'passwordPolicy': {
      const n = v && typeof v === 'object' ? (v as { minLength?: unknown }).minLength : undefined
      return typeof n === 'number' ? String(n) : ''
    }
    default:
      return JSON.stringify(v, null, type === 'json' ? 2 : undefined)
  }
}

/** 词表在列表中显示的词数。 */
const WORD_PREVIEW = 10

/** 单个自定义词：1–32 个字符、不含空白（与后端 platform.ParseCustomWords 一致，第 13.2.1 节）。 */
const MAX_WORD = 32

export type Parsed = { ok: true; value: unknown } | { ok: false }

const DURATION = /^(\d+(\.\d+)?(h|m|s))+$/

/** 表单输入 → 设置值；current 为当前值（密码策略只改 minLength，保留其他字段）。 */
export function parseSettingValue(input: unknown, type: SettingType, current?: unknown): Parsed {
  const text = typeof input === 'string' ? input : input === undefined || input === null ? '' : String(input)
  const s = text.trim()
  switch (type) {
    case 'string':
      return s ? { ok: true, value: s } : { ok: false }
    case 'duration':
      return DURATION.test(s) ? { ok: true, value: s } : { ok: false }
    case 'number':
    case 'integer': {
      if (!/^\d+(\.\d+)?$/.test(s)) return { ok: false }
      const n = Number(s)
      if (n <= 0 || (type === 'integer' && !Number.isInteger(n))) return { ok: false }
      return { ok: true, value: n }
    }
    case 'logRetentionDays':
    case 'recordRetentionDays': {
      if (!/^\d+$/.test(s)) return { ok: false }
      const n = Number(s)
      const min = type === 'logRetentionDays' ? 180 : 30
      if (n !== 0 && n < min) return { ok: false }
      return { ok: true, value: n }
    }
    case 'boolean':
      return s === 'true' ? { ok: true, value: true } : s === 'false' ? { ok: true, value: false } : { ok: false }
    case 'stringList': {
      const items = Array.isArray(input) ? input : s.split(/[\n,，、]/)
      return {
        ok: true,
        value: [...new Set(items.map((x) => String(x).trim()).filter(Boolean))],
      }
    }
    case 'wordList': {
      const words = [...new Set(text.split(/\r?\n/).map((x) => x.trim()))].filter(Boolean)
      if (words.some((w) => /\s/.test(w) || [...w].length > MAX_WORD)) return { ok: false }
      return { ok: true, value: words }
    }
    case 'passwordPolicy': {
      if (!/^\d+$/.test(s) || Number(s) < 10) return { ok: false }
      const base = current && typeof current === 'object' && !Array.isArray(current) ? current : {}
      return { ok: true, value: { ...base, minLength: Number(s) } }
    }
    case 'roleQuota': {
      const rows = Array.isArray(input) ? (input as RoleQuotaRow[]) : []
      const out: Record<string, Record<string, number>> = {}
      for (const r of rows) {
        const app = r.app?.trim()
        const role = r.role?.trim()
        if (!app || !role || typeof r.rows !== 'number' || !Number.isInteger(r.rows) || r.rows <= 0)
          return { ok: false }
        out[app] = { ...out[app], [role]: r.rows }
      }
      return { ok: true, value: out }
    }
    case 'json':
      try {
        return { ok: true, value: JSON.parse(s) as unknown }
      } catch {
        return { ok: false }
      }
  }
}
